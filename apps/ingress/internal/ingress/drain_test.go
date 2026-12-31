package ingress

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestControlHandlerDrainRequiresValidBearerToken(t *testing.T) {
	fresh := &FreshRoutes{}
	var called atomic.Int32
	handler := fresh.ControlHandlerWithOptions(nil, ControlHandlerOptions{
		DrainToken: "expected-control-token",
		OnDrain: func() {
			called.Add(1)
		},
	})

	cases := []struct {
		name   string
		method string
		auth   string
		want   int
	}{
		{name: "missing auth header", method: http.MethodPost, auth: "", want: http.StatusUnauthorized},
		{name: "wrong scheme", method: http.MethodPost, auth: "Basic expected-control-token", want: http.StatusUnauthorized},
		{name: "wrong token", method: http.MethodPost, auth: "Bearer wrong-token", want: http.StatusUnauthorized},
		{name: "method not allowed", method: http.MethodGet, auth: "Bearer expected-control-token", want: http.StatusMethodNotAllowed},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, IngressDrainControlPath, nil)
			req.RemoteAddr = "127.0.0.1:43210"
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.want, rec.Body.String())
			}
			if called.Load() != 0 {
				t.Fatalf("drain callback invoked unexpectedly (%d times)", called.Load())
			}
		})
	}

	// Empty configured token must fail closed.
	unconfigured := fresh.ControlHandlerWithOptions(nil, ControlHandlerOptions{
		DrainToken: "",
		OnDrain: func() {
			called.Add(1)
		},
	})
	req := httptest.NewRequest(http.MethodPost, IngressDrainControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer ")
	rec := httptest.NewRecorder()
	unconfigured.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unconfigured drain token status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if called.Load() != 0 {
		t.Fatalf("drain callback invoked with empty token")
	}
}

func TestControlHandlerDrainAuthorizedInvokesCallback(t *testing.T) {
	fresh := &FreshRoutes{}
	var called atomic.Int32
	handler := fresh.ControlHandlerWithOptions(nil, ControlHandlerOptions{
		DrainToken: "expected-control-token",
		OnDrain: func() {
			called.Add(1)
		},
	})

	req := httptest.NewRequest(http.MethodPost, IngressDrainControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer expected-control-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body=%q)", rec.Code, http.StatusOK, rec.Body.String())
	}
	if called.Load() != 1 {
		t.Fatalf("drain callback count = %d, want 1", called.Load())
	}
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}
	if payload["status"] != "draining" {
		t.Fatalf("status payload = %q, want %q", payload["status"], "draining")
	}

	// Subsequent authorized drain calls remain idempotent and do not invoke callback twice.
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req.Clone(req.Context()))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second drain status = %d, want %d", rec2.Code, http.StatusOK)
	}
	if called.Load() != 1 {
		t.Fatalf("drain callback count after second call = %d, want 1", called.Load())
	}
}

func TestControlHandlerDrainRejectsNonLoopbackRemoteAddr(t *testing.T) {
	fresh := &FreshRoutes{}
	var called atomic.Int32
	handler := fresh.ControlHandlerWithOptions(nil, ControlHandlerOptions{
		DrainToken: "expected-control-token",
		OnDrain:    func() { called.Add(1) },
	})

	req := httptest.NewRequest(http.MethodPost, IngressDrainControlPath, nil)
	req.RemoteAddr = "192.0.2.10:55555"
	req.Header.Set("Authorization", "Bearer expected-control-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback drain status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if called.Load() != 0 {
		t.Fatalf("drain callback invoked for non-loopback request")
	}
}
