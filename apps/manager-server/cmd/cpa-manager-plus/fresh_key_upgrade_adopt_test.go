package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	settingrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
)

func newUpgradeExternalAdoptWorkspace(t *testing.T, cpaKeys ...string) (*upgradeKeyWorkspace, *statefulExternalCPA, func()) {
	t.Helper()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "upgraded-external-adopt.sqlite")
	db, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(db); err != nil {
		t.Fatal(err)
	}
	protector, err := security.NewProtector([]byte("upgrade-external-adopt-key-32"))
	if err != nil {
		t.Fatal(err)
	}
	cred, err := security.NewAdminCredential(strategyTestAdmin, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := settingrepo.New(db).SaveAdminCredential(ctx, cred); err != nil {
		t.Fatal(err)
	}
	extMgmt := strings.Repeat("ab", 32)
	extCPA := newStatefulExternalCPA(t, extMgmt)
	extCPA.mu.Lock()
	extCPA.clientKeys = append([]string(nil), cpaKeys...)
	extCPA.mu.Unlock()

	normalizedURL, err := cpa.NormalizeV8BaseURL(extCPA.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	extIdentity := freshkeyapply.ExternalIdentity(normalizedURL)
	sealedMgmt, err := protector.ProtectString(extMgmt)
	if err != nil {
		t.Fatal(err)
	}
	nowMS := time.Now().UnixMilli()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgradeoperation.RecordExternalBindingTx(ctx, tx, upgradeoperation.ExternalBinding{
		BaseURL:       normalizedURL,
		Identity:      extIdentity,
		Generation:    extIdentity,
		ManagementKey: sealedMgmt,
		ObservedAtMS:  nowMS,
		ClientKeys:    len(cpaKeys),
	}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	recordCompletedUpgradeVerdict(t, db, model.UpgradeVerification{
		TargetMode:          model.UpgradeTargetExternal,
		SourceFingerprint:   "sha256:" + strings.Repeat("5", 64),
		Domains:             []string{model.UpgradeDomainSourceCopy, model.UpgradeDomainCPAConfig, model.UpgradeDomainIdentity},
		BindingIdentity:     extIdentity,
		BindingGeneration:   extIdentity,
		BindingObservedAtMS: nowMS,
		ObservedAtMS:        nowMS + 1,
	})
	handler, closeFn, err := newUpgradeAPIKeysHandler(upgradeAPIKeysConfig{
		DB:        db,
		Protector: protector,
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, extCPA, closeFn
}

func TestUpgradeExternalAdoptExternalRouteContract(t *testing.T) {
	adoptableOne := "upgrade-external-key-one"
	adoptableTwo := "upgrade-external-key-two"
	handler, extCPA, closeFn := newUpgradeExternalAdoptWorkspace(t, adoptableOne, adoptableTwo)
	t.Cleanup(closeFn)

	call := func(method, resource, body, contentType string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, currentInstallManagementAPIV2Prefix+resource, bytes.NewBufferString(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		handler.serveHTTP(rec, req, resource)
		return rec
	}

	// Non-POST is 405 with Allow: POST.
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		got := call(method, "api-keys/adopt-external", "", "")
		if got.Code != http.StatusMethodNotAllowed || got.Header().Get("Allow") != "POST" {
			t.Fatalf("%s adopt = %d allow=%q, want 405 POST", method, got.Code, got.Header().Get("Allow"))
		}
	}
	if got := call(http.MethodPost, "api-keys/adopt-external", "{}", "text/plain"); got.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content-type adopt = %d, want 415", got.Code)
	}
	for _, body := range []string{`{"unexpected":true}`, `[]`, `null`, `{} {}`, ``} {
		if got := call(http.MethodPost, "api-keys/adopt-external", body, "application/json"); got.Code != http.StatusBadRequest {
			t.Fatalf("invalid body %q = %d, want 400", body, got.Code)
		}
	}

	// GET api-keys reports the unmanaged summary with masked previews and no plaintext.
	listed := call(http.MethodGet, "api-keys", "", "")
	if listed.Code != http.StatusOK {
		t.Fatalf("GET api-keys = %d %s", listed.Code, listed.Body.String())
	}
	for _, secret := range []string{adoptableOne, adoptableTwo} {
		if strings.Contains(listed.Body.String(), secret) {
			t.Fatalf("GET api-keys leaked plaintext %q", secret)
		}
	}
	var listPayload struct {
		ExternalUnmanaged *struct {
			AdoptableCount int      `json:"adoptableCount"`
			Previews       []string `json:"previews"`
		} `json:"externalUnmanaged"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &listPayload); err != nil {
		t.Fatal(err)
	}
	if listPayload.ExternalUnmanaged == nil || listPayload.ExternalUnmanaged.AdoptableCount != 2 ||
		len(listPayload.ExternalUnmanaged.Previews) != 2 {
		t.Fatalf("externalUnmanaged = %+v", listPayload.ExternalUnmanaged)
	}

	// POST adopt registers both keys locally with zero CPA writes.
	adopted := call(http.MethodPost, "api-keys/adopt-external", `{}`, "application/json")
	if adopted.Code != http.StatusOK {
		t.Fatalf("POST adopt = %d %s", adopted.Code, adopted.Body.String())
	}
	if strings.Contains(adopted.Body.String(), adoptableOne) || strings.Contains(adopted.Body.String(), adoptableTwo) {
		t.Fatal("adopt response leaked plaintext")
	}
	var adoptResult freshkeyapply.ExternalAdoptResult
	if err := json.Unmarshal(adopted.Body.Bytes(), &adoptResult); err != nil {
		t.Fatal(err)
	}
	if adoptResult.AdoptedCount != 2 || adoptResult.AlreadyManagedCount != 0 {
		t.Fatalf("adopt result = %+v", adoptResult)
	}
	extCPA.mu.Lock()
	keysAfter := append([]string(nil), extCPA.clientKeys...)
	extCPA.mu.Unlock()
	if len(keysAfter) != 2 || keysAfter[0] != adoptableOne || keysAfter[1] != adoptableTwo {
		t.Fatalf("adopt mutated the user's CPA keys: %#v", keysAfter)
	}

	// Second call is idempotent.
	again := call(http.MethodPost, "api-keys/adopt-external", `{}`, "application/json")
	if again.Code != http.StatusOK {
		t.Fatalf("second adopt = %d %s", again.Code, again.Body.String())
	}
	var againResult freshkeyapply.ExternalAdoptResult
	if err := json.Unmarshal(again.Body.Bytes(), &againResult); err != nil {
		t.Fatal(err)
	}
	if againResult.AdoptedCount != 0 || againResult.AlreadyManagedCount != 2 {
		t.Fatalf("second adopt = %+v, want 0 adopted / 2 already managed", againResult)
	}

	// After adopt the list shows two adopted effective_observed keys.
	afterList := call(http.MethodGet, "api-keys", "", "")
	if afterList.Code != http.StatusOK {
		t.Fatalf("GET api-keys after adopt = %d", afterList.Code)
	}
	var afterPayload struct {
		Keys []struct {
			Origin       string `json:"origin"`
			RuntimeState string `json:"runtimeState"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(afterList.Body.Bytes(), &afterPayload); err != nil {
		t.Fatal(err)
	}
	if len(afterPayload.Keys) != 2 {
		t.Fatalf("adopted keys = %d, want 2", len(afterPayload.Keys))
	}
	for _, key := range afterPayload.Keys {
		if key.Origin != "adopted" || key.RuntimeState != "effective_observed" {
			t.Fatalf("adopted key = %+v, want origin=adopted runtimeState=effective_observed", key)
		}
	}
}

// The Upgrade host fails closed if the External target moves between the
// snapshot and the local registration.
func TestUpgradeExternalAdoptFailsClosedWhenTargetMoves(t *testing.T) {
	adoptable := "upgrade-external-key-move"
	workspace, extCPA, closeFn := newUpgradeExternalAdoptWorkspace(t, adoptable)
	t.Cleanup(closeFn)
	// After the snapshot is served, rewrite the durable binding's identity and
	// base URL to a different target, so the pre-registration re-check reports
	// a moved target.
	inner := extCPA.server.Config.Handler
	var once sync.Once
	snapshotServed := atomic.Bool{}
	extCPA.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(w, r)
		if strings.HasSuffix(r.URL.Path, "/api-keys") && r.Method == http.MethodGet {
			snapshotServed.Store(true)
			once.Do(func() {
				moved := "https://moved-target.example"
				res, err := workspace.db.ExecContext(t.Context(),
					`update upgrade_external_connect set base_url = ?, identity = ?, generation = ? where id = 1`,
					moved, freshkeyapply.ExternalIdentity(moved), freshkeyapply.ExternalIdentity(moved))
				if err != nil {
					t.Errorf("move external binding: %v", err)
					return
				}
				affected, err := res.RowsAffected()
				if err != nil || affected != 1 {
					t.Errorf("move external binding affected=%d err=%v, want 1", affected, err)
				}
			})
		}
	})
	req := httptest.NewRequest(http.MethodPost, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	workspace.serveHTTP(rec, req, "api-keys/adopt-external")
	if !snapshotServed.Load() {
		t.Fatal("the External snapshot was never served")
	}
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "external_target_moved") {
		t.Fatalf("target-move adopt = %d %s, want 409 external_target_moved", rec.Code, rec.Body.String())
	}
	keys, err := workspace.keys.List(t.Context())
	if err != nil || len(keys) != 0 {
		t.Fatalf("keys after target-move adopt = %#v %v, want none", keys, err)
	}
}

// A Managed Upgrade installation must answer the adopt route without resolving
// Managed authority or triggering its live checks.
func TestUpgradeManagedAdoptExternalDoesNotResolveManagedAuthority(t *testing.T) {
	adoptable := "managed-external-key-refused"
	workspace, _, closeFn := newUpgradeExternalAdoptWorkspace(t, adoptable)
	t.Cleanup(closeFn)
	// Mark the verdict Managed via direct SQL and point the binding row away so
	// any Managed authority resolution would fail with a non-409 error.
	workspace.managedAuthority = nil
	ctx := t.Context()
	clearBinding, err := workspace.db.ExecContext(ctx, `delete from upgrade_external_connect`)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := clearBinding.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("clear binding affected=%d err=%v, want 1", n, err)
	}
	// Rewrite the completion verification's targetMode to managed.
	var raw string
	if err := workspace.db.QueryRowContext(ctx, `select verification from upgrade_operations where id = 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	rewritten := strings.ReplaceAll(raw, "\"targetMode\":\"external\"", "\"targetMode\":\"managed\"")
	if rewritten == raw {
		t.Fatalf("verification targetMode not rewritten: %s", raw)
	}
	if _, err := workspace.db.ExecContext(ctx, `update upgrade_operations set verification = ? where id = 1`, rewritten); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", nil)
		rec := httptest.NewRecorder()
		workspace.serveHTTP(rec, req, "api-keys/adopt-external")
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
			t.Fatalf("managed %s adopt = %d allow=%q, want 405 POST", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	req := httptest.NewRequest(http.MethodPost, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	workspace.serveHTTP(rec, req, "api-keys/adopt-external")
	if rec.Code != http.StatusConflict {
		t.Fatalf("managed POST adopt = %d %s, want 409", rec.Code, rec.Body.String())
	}
}

// The Upgrade adopt route sits behind the real production canonical router:
// unauthenticated is 401, a null/cross-site Origin is 403, and the admin bearer
// with an allowed Origin reaches the route and adopts the keys.
func TestUpgradeExternalAdoptOuterRouterEnforcesAdminAuthAndCrossSiteGuard(t *testing.T) {
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	mgmtKey := strings.Repeat("a", 64)
	extCPA := newStatefulExternalCPA(t, mgmtKey)
	extCPA.mu.Lock()
	extCPA.clientKeys = []string{"upgrade-external-key-router"}
	extCPA.mu.Unlock()
	st, cfg, adminKey := seedCompletedExternalUpgradeStore(t, "/ext-console", extCPA.server.URL)
	serverApp := httpapi.New(cfg, st, nil)
	if err := attachCompletedUpgradeRouting(context.Background(), cfg, st, serverApp, nil); err != nil {
		t.Fatalf("attachCompletedUpgradeRouting(External): %v", err)
	}
	ts := httptest.NewServer(serverApp.Handler())
	defer ts.Close()

	call := func(token, origin string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ext-console/api/v2/api-keys/adopt-external", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := call("", "https://example.com"); res.StatusCode != http.StatusUnauthorized {
		_ = res.Body.Close()
		t.Fatalf("no-token adopt = %d, want 401", res.StatusCode)
	} else {
		_ = res.Body.Close()
	}
	if res := call("wrong-admin", "https://example.com"); res.StatusCode != http.StatusUnauthorized {
		_ = res.Body.Close()
		t.Fatalf("wrong-token adopt = %d, want 401", res.StatusCode)
	} else {
		_ = res.Body.Close()
	}
	if res := call(adminKey, "null"); res.StatusCode != http.StatusForbidden {
		_ = res.Body.Close()
		t.Fatalf("opaque-origin adopt = %d, want 403", res.StatusCode)
	} else {
		_ = res.Body.Close()
	}
	res := call(adminKey, "http://"+strings.TrimPrefix(ts.URL, "http://"))
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		t.Fatalf("authorized adopt = %d %s, want 200", res.StatusCode, body)
	}
	var result freshkeyapply.ExternalAdoptResult
	_ = json.NewDecoder(res.Body).Decode(&result)
	_ = res.Body.Close()
	if result.AdoptedCount != 1 {
		t.Fatalf("authorized adopt result = %+v, want 1 adopted", result)
	}
}

// The shared adopt helper checks the HTTP method before the External gate, so a
// non-External installation answers non-POST with 405 Allow: POST and POST with
// 409, in both hosts.
func TestAdoptExternalMethodFirstInNonExternalMode(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", nil)
		rec := httptest.NewRecorder()
		serveAdoptExternalKeys(rec, req, nil, false, 1, nil, nil, nil, nil)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
			t.Fatalf("non-external %s = %d allow=%q, want 405 POST", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	req := httptest.NewRequest(http.MethodPost, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	serveAdoptExternalKeys(rec, req, nil, false, 1, nil, nil, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("non-external POST = %d, want 409", rec.Code)
	}
}
