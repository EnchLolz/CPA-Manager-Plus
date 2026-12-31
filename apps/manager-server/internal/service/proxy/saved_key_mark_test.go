package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

// TestSavedKeyMarkFollowsTheCredentialActuallySent pins the one signal a gate above
// this proxy has: the path does not say whether the saved key went out, because the
// same management prefix is proxied with the caller's own header for a caller-auth
// plugin request, and the model list forwards the caller's header on a CPA path.
func TestSavedKeyMarkFollowsTheCredentialActuallySent(t *testing.T) {
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v8/management/plugins" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"plugins_enabled":true,"plugins":[{"id":"codex-invite","registered":true,"effective_enabled":true,"management_routes":[{"method":"GET","path":"/v0/management/codex-invite/invite"}]}]}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	for _, scenario := range []struct {
		name string
		path string
		call func(http.ResponseWriter, *http.Request)
		want bool
	}{
		{
			name: "management read",
			path: "/v0/management/api-keys",
			call: func(w http.ResponseWriter, r *http.Request) { fixture.service.ProxyManagement(w, r, writeProxyError) },
			want: true,
		},
		{
			name: "plugin management",
			path: "/v0/management/codex-invite/invite",
			call: func(w http.ResponseWriter, r *http.Request) { fixture.service.ProxyPluginManagement(w, r, writeProxyError) },
			want: true,
		},
		{
			name: "plugin management with caller auth",
			path: "/v0/management/codex-invite/invite",
			call: func(w http.ResponseWriter, r *http.Request) {
				fixture.service.ProxyPluginManagementWithCallerAuth(w, r, writeProxyError)
			},
			want: false,
		},
		{
			// The one CPA v8 subtree Manager forwards is an admin read that
			// presents the saved management key, so the External cutover must
			// gate it as one.
			name: "v8 api-key groups",
			path: "/v8/management/config/api-keys/claude",
			call: func(w http.ResponseWriter, r *http.Request) {
				fixture.service.ProxyV8APIKeysConfig(w, r, writeProxyError, func(w http.ResponseWriter) {
					w.WriteHeader(http.StatusMethodNotAllowed)
				})
			},
			want: true,
		},
		{
			name: "model list",
			path: "/v1/models",
			call: func(w http.ResponseWriter, r *http.Request) {
				fixture.service.ProxyModelList(w, r, writeProxyError, func(w http.ResponseWriter) {
					w.WriteHeader(http.StatusMethodNotAllowed)
				})
			},
			want: false,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, mark := WithSavedKeyMark(t.Context())
			request := httptest.NewRequest(http.MethodGet, scenario.path, nil).WithContext(ctx)
			scenario.call(httptest.NewRecorder(), request)
			if mark.Attached() != scenario.want {
				t.Fatalf("saved key attached = %v, want %v", mark.Attached(), scenario.want)
			}
		})
	}
}

func TestUpstreamURLOverrideResolvesWithoutSavedKeyAndFailsClosedForSavedKeyRoutes(t *testing.T) {
	var decoyHits atomic.Int64
	decoy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decoyHits.Add(1)
		t.Errorf("persisted legacy destination was contacted unexpectedly: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(decoy.Close)

	var targetHits atomic.Int64
	var sawAuth atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		if r.Header.Get("Authorization") != "" {
			sawAuth.Add(1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><body>ok</body></html>"))
	}))
	t.Cleanup(target.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "upstream-url-override.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if err := st.SaveSetup(context.Background(), store.Setup{
		CPAUpstreamURL: decoy.URL,
		ManagementKey:  "drifted-legacy-key",
	}); err != nil {
		t.Fatalf("save setup: %v", err)
	}

	svc := New(managerconfig.New(config.Config{}, st, nil), st)

	if got := WithUpstreamURLOverride(context.Background(), ""); got != context.Background() {
		t.Fatal("WithUpstreamURLOverride with empty URL modified context")
	}

	urlOnlyCtx := WithUpstreamURLOverride(context.Background(), target.URL)
	resolved, configured, err := svc.resolveSetup(urlOnlyCtx)
	if err != nil || !configured {
		t.Fatalf("resolveSetup(urlOnly) = (%+v, %v, %v), want configured without error", resolved, configured, err)
	}
	if resolved.CPAUpstreamURL != target.URL || resolved.ManagementKey != "" {
		t.Fatalf("resolveSetup(urlOnly) = %+v, want url=%q empty ManagementKey", resolved, target.URL)
	}

	bothCtx := WithSavedSetupOverride(urlOnlyCtx, target.URL, "explicit-saved-key")
	bothResolved, bothConfigured, err := svc.resolveSetup(bothCtx)
	if err != nil || !bothConfigured || bothResolved.ManagementKey != "explicit-saved-key" {
		t.Fatalf("resolveSetup(both) = (%+v, %v, %v), want saved override precedence", bothResolved, bothConfigured, err)
	}

	urlOnlyAfterSaved := WithUpstreamURLOverride(bothCtx, decoy.URL)
	resolved, configured, err = svc.resolveSetup(urlOnlyAfterSaved)
	if err != nil || !configured || resolved.CPAUpstreamURL != decoy.URL || resolved.ManagementKey != "" {
		t.Fatalf("URL-only override must replace previous setup: configured=%v err=%v", configured, err)
	}

	writeErr := func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	}

	// Saved-key route must fail closed (428) when only WithUpstreamURLOverride is attached.
	mgmtReq := httptest.NewRequest(http.MethodGet, "/v0/management/config", nil).WithContext(urlOnlyCtx)
	mgmtRec := httptest.NewRecorder()
	svc.ProxyManagement(mgmtRec, mgmtReq, writeErr)
	if mgmtRec.Code != http.StatusPreconditionRequired {
		t.Fatalf("ProxyManagement with URL-only override status = %d, want 428 (body=%q)", mgmtRec.Code, mgmtRec.Body.String())
	}

	// Caller-auth plugin resource forwards to target.URL without reading legacy setup or injecting saved key.
	resReq := httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo/index.html", nil).WithContext(urlOnlyCtx)
	resReq.Header.Set("Sec-Fetch-Site", "same-origin")
	resReq.Header.Set("Sec-Fetch-Dest", "iframe")
	resRec := httptest.NewRecorder()
	svc.ProxyPluginResourceWithCallerAuth(resRec, resReq, writeErr)
	if resRec.Code != http.StatusOK {
		t.Fatalf("ProxyPluginResourceWithCallerAuth status = %d, want 200 (body=%q)", resRec.Code, resRec.Body.String())
	}
	if decoyHits.Load() != 0 {
		t.Fatalf("legacy decoy destination hit %d times", decoyHits.Load())
	}
	if targetHits.Load() != 1 || sawAuth.Load() != 0 {
		t.Fatalf("targetHits=%d sawAuth=%d, want 1 and 0", targetHits.Load(), sawAuth.Load())
	}
}
