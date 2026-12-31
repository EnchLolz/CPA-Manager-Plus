package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestControlHandlerRequireTokenForLoopback(t *testing.T) {
	desired := FreshRouteState{
		InstallationID: "inst-user-1",
		Generation:     "1",
		OperationID:    "op-user-1",
		Revision:       2,
		Target:         "/console",
		Committed:      true,
	}
	routes := &FreshRoutes{}
	var drained atomic.Bool
	handler := routes.ControlHandlerWithOptions(
		func(context.Context) (FreshRouteState, error) { return desired, nil },
		ControlHandlerOptions{
			DrainToken:              "instance-a-token",
			RoutingToken:            "instance-a-token",
			RequireTokenForLoopback: true,
			OnDrain:                 func() { drained.Store(true) },
		},
	)

	payload, err := json.Marshal(desired)
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}

	// Missing token on loopback GET must be rejected.
	req := httptest.NewRequest(http.MethodGet, FreshRoutingControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET without token on loopback = %d, want 401", rec.Code)
	}

	// Wrong/cross-instance token on loopback GET and PUT must be rejected.
	req = httptest.NewRequest(http.MethodGet, FreshRoutingControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer instance-b-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET with wrong token on loopback = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPut, FreshRoutingControlPath, bytes.NewReader(payload))
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer instance-b-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT with wrong token on loopback = %d, want 401", rec.Code)
	}

	// Valid token on loopback PUT and GET succeeds.
	req = httptest.NewRequest(http.MethodPut, FreshRoutingControlPath, bytes.NewReader(payload))
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer instance-a-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT with valid token on loopback = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, FreshRoutingControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer instance-a-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with valid token on loopback = %d, want 200", rec.Code)
	}

	// Drain rejects missing/wrong token and accepts valid token.
	req = httptest.NewRequest(http.MethodPost, IngressDrainControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer instance-b-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || drained.Load() {
		t.Fatalf("drain with wrong token = %d (drained=%v), want 401/false", rec.Code, drained.Load())
	}

	req = httptest.NewRequest(http.MethodPost, IngressDrainControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("Authorization", "Bearer instance-a-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !drained.Load() {
		t.Fatalf("drain with valid token = %d (drained=%v), want 200/true", rec.Code, drained.Load())
	}
}

func TestControlHandlerRequireTokenForLoopbackEmptyTokenFailsClosed(t *testing.T) {
	routes := &FreshRoutes{}
	handler := routes.ControlHandlerWithOptions(nil, ControlHandlerOptions{
		RequireTokenForLoopback: true,
	})
	req := httptest.NewRequest(http.MethodGet, FreshRoutingControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET with RequireTokenForLoopback and empty token = %d, want 403", rec.Code)
	}
}

func TestControlHandlerDefaultLoopbackCompatibilityUnchanged(t *testing.T) {
	routes := &FreshRoutes{}
	handler := routes.ControlHandlerWithOptions(nil, ControlHandlerOptions{
		RoutingToken:            "optional-token",
		RequireTokenForLoopback: false,
	})
	req := httptest.NewRequest(http.MethodGet, FreshRoutingControlPath, nil)
	req.RemoteAddr = "127.0.0.1:43210"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("default loopback GET compatibility = %d, want 200", rec.Code)
	}
}
