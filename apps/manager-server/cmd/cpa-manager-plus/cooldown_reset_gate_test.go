package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

// cooldownResetUpstream is a fake CPA that records every upstream request so a
// test can prove both the forwarded shape and that no deprecated /v0/management
// path was touched.
type cooldownResetUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	hits   []cooldownResetHit
	v0Hits atomic.Int32
}

type cooldownResetHit struct {
	method string
	path   string
	body   string
	auth   string
}

func newCooldownResetUpstream(t *testing.T, managementKey string) *cooldownResetUpstream {
	t.Helper()
	upstream := &cooldownResetUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/") {
			upstream.v0Hits.Add(1)
		}
		if r.Header.Get("Authorization") != "Bearer "+managementKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		upstream.mu.Lock()
		upstream.hits = append(upstream.hits, cooldownResetHit{
			method: r.Method,
			path:   r.URL.Path,
			body:   string(rawBody),
			auth:   r.Header.Get("Authorization"),
		})
		upstream.mu.Unlock()
		w.Header().Set("X-CPA-Version", "v8.0.69")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v8/management/routing/cooldown/reset":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok", "auth_index": "auth-1", "models": []string{},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "not_found"})
		}
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (u *cooldownResetUpstream) recorded() []cooldownResetHit {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]cooldownResetHit(nil), u.hits...)
}

// forwarded records only requests the Manager meant to forward to CPA. The
// upgrade external gate wraps every successful response with the plugin
// support header, which asynchronously launches a GET /v8/management/config
// capability probe; that probe is not part of the forwarded request under test.
func (u *cooldownResetUpstream) forwarded() []cooldownResetHit {
	u.mu.Lock()
	defer u.mu.Unlock()
	hits := make([]cooldownResetHit, 0, len(u.hits))
	for _, hit := range u.hits {
		if hit.method == http.MethodGet && hit.path == "/v8/management/config" {
			continue
		}
		hits = append(hits, hit)
	}
	return hits
}

func TestCooldownResetForwardedThroughFreshExternalGate(t *testing.T) {
	const managementKey = "cooldown-external-0000111122223333444455556666777788889999aaaabbbb"
	upstream := newCooldownResetUpstream(t, managementKey)
	app := newExternalApp(t, upstream.server.URL, managementKey)

	const resource = "cpamp/v8/management/routing/cooldown/reset"
	body := `{"auth_index":"auth-1"}`

	// Wrong method is rejected locally (without forwarding to CPA).
	if res := gatewayRequest(t, app, http.MethodGet, resource, "", ""); res.Code != http.StatusMethodNotAllowed && res.Code != http.StatusNotFound {
		t.Fatalf("External GET cooldown/reset = %d %s, want method-guard rejection (404/405)", res.Code, res.Body.String())
	}
	if hits := upstream.recorded(); len(hits) != 0 {
		t.Fatalf("External GET cooldown/reset forwarded %d requests to CPA, want 0", len(hits))
	}

	// No admin auth is rejected with 401 and never reaches CPA.
	unauth := httptest.NewRecorder()
	unauthReq := httptest.NewRequest(http.MethodPost, currentInstallManagementAPIV2Prefix+resource, strings.NewReader(body))
	unauthReq.Header.Set("Content-Type", "application/json")
	app.canonicalAPI(unauth, unauthReq)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("External unauthenticated POST cooldown/reset = %d %s, want 401", unauth.Code, unauth.Body.String())
	}
	if hits := upstream.recorded(); len(hits) != 0 {
		t.Fatalf("External unauthenticated POST forwarded %d requests to CPA, want 0", len(hits))
	}

	// Authenticated POST is forwarded once with the saved management key.
	res := gatewayRequest(t, app, http.MethodPost, resource, body, "application/json")
	if res.Code != http.StatusOK {
		t.Fatalf("External POST cooldown/reset = %d %s, want 200", res.Code, res.Body.String())
	}
	hits := upstream.recorded()
	if len(hits) != 1 || hits[0].method != http.MethodPost || hits[0].path != "/v8/management/routing/cooldown/reset" {
		t.Fatalf("External upstream hits = %+v, want one POST /v8/management/routing/cooldown/reset", hits)
	}
	if hits[0].body != body {
		t.Fatalf("External upstream body = %q, want %q", hits[0].body, body)
	}
	if hits[0].auth != "Bearer "+managementKey {
		t.Fatalf("External upstream auth = %q, want saved management key", hits[0].auth)
	}
	if v0 := upstream.v0Hits.Load(); v0 != 0 {
		t.Fatalf("External cooldown/reset hit deprecated /v0/management %d times, want 0", v0)
	}
}

func TestCooldownResetForwardedThroughUpgradeExternalGate(t *testing.T) {
	const managementKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	upstream := newCooldownResetUpstream(t, managementKey)
	st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", upstream.server.URL)
	if err := st.SaveManagerConfig(context.Background(), model.ManagerConfig{
		CPAConnection: model.ManagerCPAConnectionConfig{
			CPABaseURL:    upstream.server.URL,
			ManagementKey: managementKey,
		},
	}); err != nil {
		t.Fatal(err)
	}
	serverApp := httpapi.New(cfg, st, nil)
	// Cancel when the test ends so the plugin capability probe started by
	// withSupportPluginHeader terminates instead of leaking past cleanup.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := attachCompletedUpgradeRouting(ctx, cfg, st, serverApp, nil); err != nil {
		t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
	}
	ts := httptest.NewServer(serverApp.Handler())
	defer ts.Close()

	const resourceURL = "/ext-console/api/v2/cpamp/v8/management/routing/cooldown/reset"
	body := `{"auth_index":"auth-1"}`

	call := func(method, token string) *http.Response {
		t.Helper()
		var reader io.Reader
		if method == http.MethodPost {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, ts.URL+resourceURL, reader)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// Method guard: GET with admin is rejected locally (404/405) and never reaches CPA.
	if res := call(http.MethodGet, adminKey); res.StatusCode != http.StatusMethodNotAllowed && res.StatusCode != http.StatusNotFound {
		drainAndClose(res)
		t.Fatalf("Upgrade External GET cooldown/reset = %d, want method-guard rejection (404/405)", res.StatusCode)
	} else {
		drainAndClose(res)
	}
	if hits := upstream.forwarded(); len(hits) != 0 {
		t.Fatalf("Upgrade External GET forwarded %d requests to CPA, want 0", len(hits))
	}

	// Auth: no admin token is 401 and never reaches CPA.
	if res := call(http.MethodPost, ""); res.StatusCode != http.StatusUnauthorized {
		drainAndClose(res)
		t.Fatalf("Upgrade External unauthenticated POST cooldown/reset = %d, want 401", res.StatusCode)
	} else {
		drainAndClose(res)
	}
	if hits := upstream.forwarded(); len(hits) != 0 {
		t.Fatalf("Upgrade External unauthenticated POST forwarded %d requests to CPA, want 0", len(hits))
	}

	// Authenticated POST is forwarded once with the saved management key.
	res := call(http.MethodPost, adminKey)
	raw, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("Upgrade External POST cooldown/reset = %d %s, want 200", res.StatusCode, raw)
	}
	hits := upstream.forwarded()
	if len(hits) != 1 || hits[0].method != http.MethodPost || hits[0].path != "/v8/management/routing/cooldown/reset" {
		t.Fatalf("Upgrade External upstream hits = %+v, want one POST /v8/management/routing/cooldown/reset", hits)
	}
	if hits[0].body != body {
		t.Fatalf("Upgrade External upstream body = %q, want %q", hits[0].body, body)
	}
	if hits[0].auth != "Bearer "+managementKey {
		t.Fatalf("Upgrade External upstream auth = %q, want saved management key", hits[0].auth)
	}
	if v0 := upstream.v0Hits.Load(); v0 != 0 {
		t.Fatalf("Upgrade External cooldown/reset hit deprecated /v0/management %d times, want 0", v0)
	}
}

func drainAndClose(res *http.Response) {
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
}
