package updatecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	adminauthsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	updatechecksvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/updatecheck"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

// TestHandler_ReverseProxyTimeoutAsyncActivationE2E simulates a strict reverse
// proxy (like 1Panel/Nginx proxy_read_timeout) whose response-header deadline
// is shorter than the online SQLite pre-slot snapshot duration:
//   - legacy synchronous activation hits 504 Gateway Timeout through the proxy;
//   - async_v1 activation returns 202 Accepted immediately through the exact
//     same proxy, completes the real online SQLite snapshot after the HTTP
//     connection closes, and hands off cleanly to the Launcher.
func TestHandler_ReverseProxyTimeoutAsyncActivationE2E(t *testing.T) {
	t.Cleanup(func() {
		middleware.ReleaseProcessTrialHold()
	})

	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	seedUpdateCheckFixture(t, st, "v2.0.0-beta.8")

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "cpamp.db")
	dataKeyPath := filepath.Join(tmpDir, "data.key")
	if err := os.WriteFile(dataKeyPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatalf("write data.key: %v", err)
	}
	sqlDB, err := sqliterepo.Open(dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	var launcherMu sync.Mutex
	var launcherActivated bool
	var launcherSnapDir string
	launcherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/launcher/slot/status":
			launcherMu.Lock()
			activated := launcherActivated
			launcherMu.Unlock()
			stPayload := updatechecksvc.LauncherSlotStatus{
				Supported:      true,
				State:          "committed",
				BaseVersion:    "v2.0.0-beta.5",
				RunningVersion: "v2.0.0-beta.7",
				ActiveSlot:     "v2.0.0-beta.7",
				StagedSlots:    []string{"v2.0.0-beta.8"},
			}
			if activated {
				stPayload.State = "trial"
				stPayload.ActiveSlot = "v2.0.0-beta.8"
				stPayload.ActiveAttemptID = "attempt-1234abcd5678ef01"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(stPayload)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/launcher/slot/activate":
			var req updatechecksvc.LauncherActivateRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			launcherMu.Lock()
			launcherActivated = true
			launcherSnapDir = req.SnapshotDir
			launcherMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(updatechecksvc.SlotActionAccepted{
				Accepted:            true,
				TargetVersion:       req.TargetVersion,
				TrialTimeoutSeconds: 60,
				AttemptID:           req.AttemptID,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(launcherSrv.Close)

	tokenFile := filepath.Join(tmpDir, "launcher-token")
	if err := os.WriteFile(tokenFile, []byte("token\n"), 0o600); err != nil {
		t.Fatalf("write launcher token: %v", err)
	}
	launcherClient, err := updatechecksvc.NewLauncherClient(launcherSrv.URL, tokenFile)
	if err != nil {
		t.Fatalf("NewLauncherClient: %v", err)
	}
	svc := updatechecksvc.New(st, "v2.0.0-beta.7", strings.Repeat("b", 40), false)
	svc.WithLauncherClient(launcherClient).
		WithCurrentSchemaGeneration(4).
		WithHostPlatform("linux", "amd64")
	svc.SetActivationStatePath(filepath.Join(tmpDir, "runtime-state", "slot-activation-state.json"))
	svc.SetAsyncLogger(func(string, ...any) {})

	gate := middleware.NewTrialHoldGate(false, "")
	middleware.SetProcessTrialHoldGate(gate)
	t.Cleanup(func() { middleware.SetProcessTrialHoldGate(nil) })

	svc.SetPreActivateFence(func(ctx context.Context) (func(), error) {
		middleware.EngageProcessTrialHold()
		if err := middleware.WaitOtherInflightMutations(ctx); err != nil {
			middleware.ReleaseProcessTrialHold()
			return nil, err
		}
		return func() { middleware.ReleaseProcessTrialHold() }, nil
	})
	runSlowRealSnapshot := func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
		if onPhase != nil {
			onPhase(sqliterepo.OnlineSnapshotPhaseSnapshotting)
		}
		// Exceeds the reverse proxy's 250ms ResponseHeaderTimeout.
		select {
		case <-time.After(450 * time.Millisecond):
		case <-ctx.Done():
			return "", 0, ctx.Err()
		}
		snapDir := filepath.Join(tmpDir, "backups", "pre-slot-beta7-to-beta8-"+time.Now().UTC().Format("150405.000000000"))
		if err := sqliterepo.CreateOnlineSnapshotWithProgress(ctx, sqlDB, dbPath, dataKeyPath, snapDir, onPhase); err != nil {
			return "", 0, err
		}
		return snapDir, sqliterepo.CurrentSchemaGeneration, nil
	}
	svc.WithPreSlotSnapshot(func(ctx context.Context, targetVersion string) (string, int, error) {
		return runSlowRealSnapshot(ctx, targetVersion, nil)
	})
	svc.SetPreSlotSnapshotWithProgress(runSlowRealSnapshot)

	handler := &Handler{App: &app.Context{
		Config:             cfg,
		AdminAuthService:   adminauthsvc.New(cfg, st),
		UpdateCheckService: svc,
	}}
	managerSrv := httptest.NewServer(gate.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.Handle(w, r)
	})))
	t.Cleanup(managerSrv.Close)

	upstreamURL, err := url.Parse(managerSrv.URL)
	if err != nil {
		t.Fatalf("parse upstream: %v", err)
	}
	rp := httputil.NewSingleHostReverseProxy(upstreamURL)
	rp.Transport = &http.Transport{
		ResponseHeaderTimeout: 250 * time.Millisecond,
	}
	rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		w.WriteHeader(http.StatusGatewayTimeout)
	}
	proxySrv := httptest.NewServer(rp)
	t.Cleanup(proxySrv.Close)

	doProxyReq := func(method, path, body string) *http.Response {
		t.Helper()
		var reader *bytes.Reader
		if body != "" {
			reader = bytes.NewReader([]byte(body))
		} else {
			reader = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(method, proxySrv.URL+path, reader)
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("proxy %s %s failed: %v", method, path, err)
		}
		return resp
	}

	// 1. Legacy synchronous activate hits the 250ms reverse proxy header timeout -> 504!
	legacyResp := doProxyReq(http.MethodPost, "/usage-service/updates/slot/activate", `{"version":"v2.0.0-beta.8","attempt_id":"attempt-9999000011112222"}`)
	_ = legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 on legacy sync activate through 250ms proxy, got %d", legacyResp.StatusCode)
	}
	// Deterministically wait for the canceled legacy sync handler to release write hold.
	waitReleaseDeadline := time.Now().Add(2 * time.Second)
	for middleware.IsProcessTrialHoldActive() && time.Now().Before(waitReleaseDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if middleware.IsProcessTrialHoldActive() {
		t.Fatalf("expected canceled legacy sync handler to release write hold")
	}

	// 2. Async activate through the EXACT same 250ms reverse proxy returns 202 immediately!
	start := time.Now()
	asyncResp := doProxyReq(http.MethodPost, "/usage-service/updates/slot/activate", `{"version":"v2.0.0-beta.8","attempt_id":"attempt-1234abcd5678ef01","activation_mode":"async_v1"}`)
	var accepted updatechecksvc.SlotActionAccepted
	if err := json.NewDecoder(asyncResp.Body).Decode(&accepted); err != nil {
		t.Fatalf("decode accepted: %v", err)
	}
	_ = asyncResp.Body.Close()
	if asyncResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted through proxy, got %d", asyncResp.StatusCode)
	}
	if time.Since(start) >= 250*time.Millisecond {
		t.Fatalf("expected async 202 before 250ms proxy timeout, took %v", time.Since(start))
	}
	if accepted.ActivationMode != updatechecksvc.ActivationModeAsyncV1 || accepted.Phase != updatechecksvc.ActivationPhaseAccepted {
		t.Fatalf("unexpected accepted payload: %+v", accepted)
	}

	// 3. Poll GET /usage-service/updates?attempt_id=... through the proxy until handoff_confirmed.
	deadline := time.Now().Add(3 * time.Second)
	var sawPreHandoff bool
	var confirmed bool
	for time.Now().Before(deadline) {
		getResp := doProxyReq(http.MethodGet, "/usage-service/updates?attempt_id=attempt-1234abcd5678ef01", "")
		var stPayload updatechecksvc.Status
		_ = json.NewDecoder(getResp.Body).Decode(&stPayload)
		_ = getResp.Body.Close()
		if getResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on poll, got %d", getResp.StatusCode)
		}
		if stPayload.SelfUpdate != nil && stPayload.SelfUpdate.ActivationOperation != nil {
			op := stPayload.SelfUpdate.ActivationOperation
			if op.Phase == updatechecksvc.ActivationPhaseSnapshotting || op.Phase == updatechecksvc.ActivationPhaseVerifyingSnapshot || op.Phase == updatechecksvc.ActivationPhaseQuiescing {
				sawPreHandoff = true
			}
			if op.Phase == updatechecksvc.ActivationPhaseActivating && op.HandoffConfirmed {
				confirmed = true
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !confirmed {
		t.Fatalf("timed out waiting for async activation handoff_confirmed through reverse proxy")
	}
	if !sawPreHandoff {
		t.Fatalf("expected to observe at least one pre-handoff phase during 450ms snapshot")
	}
	launcherMu.Lock()
	activated := launcherActivated
	snapDir := launcherSnapDir
	launcherMu.Unlock()
	if !activated || snapDir == "" {
		t.Fatalf("expected launcher activate with real SQLite snapshot dir")
	}
	if _, err := os.Stat(filepath.Join(snapDir, "manifest.json")); err != nil {
		t.Fatalf("expected valid online snapshot manifest.json at %s: %v", snapDir, err)
	}

	// 4. Invalid, empty, and duplicate attempt_id queries all return 400 (M-4).
	for _, badQuery := range []string{
		"/usage-service/updates?attempt_id=not-valid",
		"/usage-service/updates?attempt_id=",
		"/usage-service/updates?attempt_id=attempt-1234abcd5678ef01&attempt_id=attempt-1234abcd5678ef02",
	} {
		badGet := doProxyReq(http.MethodGet, badQuery, "")
		_ = badGet.Body.Close()
		if badGet.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", badQuery, badGet.StatusCode)
		}
	}
	badPost := doProxyReq(http.MethodPost, "/usage-service/updates/slot/activate", `{"version":"v2.0.0-beta.8","activation_mode":"bogus"}`)
	_ = badPost.Body.Close()
	if badPost.StatusCode != http.StatusServiceUnavailable && badPost.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 503 (under trial hold) or 400 for invalid activation_mode, got %d", badPost.StatusCode)
	}
}
