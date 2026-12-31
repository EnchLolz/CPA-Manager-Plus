package cpa

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchPluginManagementRoutes_SupportedV8129(t *testing.T) {
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/plugins" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"plugins_enabled": true,
			"plugins": [
				{
					"id": "workbuddy",
					"registered": true,
					"effective_enabled": true,
					"fused": false,
					"management_routes": [
						{"method": "get", "path": "/v0/management/workbuddy/status"},
						{"method": "POST", "path": "workbuddy/sync"},
						{"method": "GET", "path": "/v0/management/workbuddy/status"}
					]
				},
				{
					"id": "disabled-plugin",
					"registered": true,
					"effective_enabled": false,
					"fused": false,
					"management_routes": [
						{"method": "GET", "path": "/v0/management/disabled/secret"}
					]
				},
				{
					"id": "fused-plugin",
					"registered": true,
					"effective_enabled": true,
					"fused": true,
					"management_routes": [
						{"method": "GET", "path": "/v0/management/fused/secret"}
					]
				},
				{
					"id": "unregistered-plugin",
					"registered": false,
					"effective_enabled": true
				}
			]
		}`))
	}))
	defer srv.Close()

	obs, err := FetchPluginManagementRoutes(context.Background(), srv.URL, "cpa-secret-key")
	if err != nil {
		t.Fatalf("FetchPluginManagementRoutes error = %v", err)
	}
	if seenAuth != "Bearer cpa-secret-key" {
		t.Fatalf("Authorization = %q, want Bearer cpa-secret-key", seenAuth)
	}
	if obs.Outcome != PluginManagementRoutesSupported || !obs.PluginsEnabled {
		t.Fatalf("unexpected obs: %+v", obs)
	}
	if len(obs.Routes) != 2 {
		t.Fatalf("got %d routes, want 2: %+v", len(obs.Routes), obs.Routes)
	}
	if obs.Routes[0].Method != http.MethodGet || obs.Routes[0].Path != "/v0/management/workbuddy/status" || obs.Routes[0].Subpath != "workbuddy/status" {
		t.Fatalf("unexpected route[0]: %+v", obs.Routes[0])
	}
	if obs.Routes[1].Method != http.MethodPost || obs.Routes[1].Path != "/v0/management/workbuddy/sync" || obs.Routes[1].Subpath != "workbuddy/sync" {
		t.Fatalf("unexpected route[1]: %+v", obs.Routes[1])
	}
}

func TestFetchPluginManagementRoutes_UnsupportedLegacyCPA(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "404", status: http.StatusNotFound, body: `{"error":"not found"}`},
		{
			name:   "omitted_management_routes_on_registered_plugin",
			status: http.StatusOK,
			body:   `{"plugins_enabled":true,"plugins":[{"id":"legacy","registered":true,"effective_enabled":true}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			obs, err := FetchPluginManagementRoutes(context.Background(), srv.URL, "k")
			if err != nil {
				t.Fatalf("unexpected error = %v", err)
			}
			if obs.Outcome != PluginManagementRoutesUnsupported {
				t.Fatalf("outcome = %q, want unsupported", obs.Outcome)
			}
		})
	}
}

func TestFetchPluginManagementRoutes_FailClosedErrorsAndGate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		wantErr error
	}{
		{name: "401", status: http.StatusUnauthorized, wantErr: ErrManagementRejected},
		{name: "403", status: http.StatusForbidden, wantErr: ErrManagementClientForbidden},
		{name: "500", status: http.StatusInternalServerError, body: "boom"},
		{name: "malformed_missing_plugins", status: http.StatusOK, body: `{"ok":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if tc.body != "" {
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer srv.Close()

			var observedStatus int
			ctx := WithExternalHeaderObserver(context.Background(), func(status int, _ bool) {
				observedStatus = status
			})
			obs, err := FetchPluginManagementRoutes(ctx, srv.URL, "k")
			if err == nil {
				t.Fatalf("expected error, got nil (obs=%+v)", obs)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if obs.Outcome != PluginManagementRoutesError {
				t.Fatalf("outcome = %q, want error", obs.Outcome)
			}
			if observedStatus != tc.status {
				t.Fatalf("observed status = %d, want %d", observedStatus, tc.status)
			}
		})
	}

	t.Run("honors_external_saved_credential_gate", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer gated-key" {
				t.Fatalf("unexpected auth %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"plugins_enabled":false,"plugins":[]}`))
		}))
		defer srv.Close()

		gateCalled := false
		ctx := WithExternalSavedCredentialGate(context.Background(), func(ctx context.Context, fn func(context.Context, ExternalSavedCredentialTarget) error) error {
			gateCalled = true
			return fn(ctx, ExternalSavedCredentialTarget{
				BaseURL:       srv.URL,
				ManagementKey: "gated-key",
			})
		})
		obs, err := FetchPluginManagementRoutes(ctx, "http://stale.invalid", "stale")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !gateCalled {
			t.Fatal("expected ExternalSavedCredentialGate to be called")
		}
		if obs.Outcome != PluginManagementRoutesSupported || obs.PluginsEnabled {
			t.Fatalf("unexpected obs: %+v", obs)
		}
	})
}

func TestNormalizePluginManagementRoutePath(t *testing.T) {
	for _, valid := range []struct {
		raw      string
		wantFull string
		wantSub  string
	}{
		{"/v0/management/workbuddy/status", "/v0/management/workbuddy/status", "workbuddy/status"},
		{"workbuddy/sync", "/v0/management/workbuddy/sync", "workbuddy/sync"},
		{"/codex-invite/accounts/", "/v0/management/codex-invite/accounts", "codex-invite/accounts"},
	} {
		full, sub, ok := NormalizePluginManagementRoutePath(valid.raw)
		if !ok || full != valid.wantFull || sub != valid.wantSub {
			t.Fatalf("Normalize(%q) = (%q, %q, %v), want (%q, %q, true)", valid.raw, full, sub, ok, valid.wantFull, valid.wantSub)
		}
	}
	for _, invalid := range []string{
		"",
		"/",
		"/v0/management",
		"/v0/management/",
		"/v0/management/../config",
		"/v0/management/foo//bar",
		"/v0/management/foo?x=1",
		"/v0/management/foo;bar=1",
		"/v0/management/foo%2fbar",
		"/v0/management/foo/:id",
		"/v0/management/foo/*",
	} {
		if _, _, ok := NormalizePluginManagementRoutePath(invalid); ok {
			t.Fatalf("Normalize(%q) unexpectedly succeeded", invalid)
		}
	}
}
