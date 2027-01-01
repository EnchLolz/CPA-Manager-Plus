package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	usageadapter "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityusage"
	usageapp "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityusage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	collectorsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
	managerconfigsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

type externalCollectorFixture struct {
	ctx      context.Context
	upstream *mockUpgradeUsageCPA
	store    *store.Store
	manager  *collector.Manager
	worker   *worker.CollectorWorker
	owner    *upgradeCanonicalServer
	handler  http.Handler
	adminKey string
}

func newExternalCollectorFixture(t *testing.T, env bool, poll time.Duration, enabled bool) *externalCollectorFixture {
	t.Helper()
	t.Setenv("CPAMP_INGRESS_CONTROL_URL", "")
	t.Setenv("CPAMP_PUBLIC_ORIGIN", "")
	key := strings.Repeat("a", 64)
	upstream := newMockUpgradeUsageCPA(t, key)
	_, path, keyPath, protector, adminKey := seedUpgradeUsageStartupStore(
		t, model.UpgradeTargetExternal, upstream.server.URL, key, &enabled, "", 0, "/ext-console",
	)
	st, err := store.Open(path, protector)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.Config{
		DBPath: path, DataKeyPath: keyPath, CollectorMode: "http", PollInterval: poll,
		Queue: "live", PopSide: "right", BatchSize: 75, TLSSkipVerify: false,
	}
	if env {
		// The worker keeps this spelling. The verified install omits the trailing slash.
		cfg.CPAUpstreamURL, cfg.ManagementKey = upstream.server.URL+"/", key
	}
	manager := collector.NewManager(cfg, st)
	w := worker.NewCollectorWorker(cfg, st, collectorsvc.New(manager))
	app := httpapi.New(cfg, st, manager)
	usage := usageapp.New(usageadapter.New(st.SQLDB()), func() usageapp.CollectionPhase {
		return collectionPhaseFor(manager.Status().Collector)
	})
	ws, closeWS, err := newUpgradeAPIKeysHandler(upgradeAPIKeysConfig{
		DB: st.SQLDB(), Protector: protector, Usage: usage,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeWS)
	t.Cleanup(func() { _ = manager.StopAndWait(context.Background()) })
	attachUpgradeUsageStartupObserver(manager, upgradeUsageStartupConfig{
		DB: st.SQLDB(), Store: st, Protector: protector, Usage: usage, Rejection: ws.rejection,
		ManagerConfigService: app.AppContext().ManagerConfigService, CollectorWorker: w,
	})
	var owner *upgradeCanonicalServer
	if err := attachCompletedUpgradeRouting(t.Context(), cfg, st, app, ws.gatewayAdmitted, upgradeCanonicalDependencies{
		Protector: protector, Workspace: ws, CollectorWorker: w, CanonicalOut: &owner,
	}); err != nil {
		t.Fatal(err)
	}
	// The test context is cancelled before cleanup. Join the background
	// capability probe before closing the store and removing its SQLite files.
	t.Cleanup(owner.Wait)
	return &externalCollectorFixture{t.Context(), upstream, st, manager, w, owner, app.Handler(), adminKey}
}

func (f *externalCollectorFixture) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(f.ctx, method, "/ext-console/api/v2/"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.adminKey)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func waitRecorder(t *testing.T, ch <-chan *httptest.ResponseRecorder, label string) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-ch:
		return rec
	case <-time.After(5 * time.Second):
		t.Fatalf("%s timed out waiting for HTTP response", label)
		return nil
	}
}

func (f *externalCollectorFixture) request(t *testing.T, method, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := f.do(method, path, body)
	if rec.Code != want {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (f *externalCollectorFixture) saved(t *testing.T) model.ManagerConfig {
	t.Helper()
	cfg, ok, err := f.store.LoadManagerConfig(t.Context())
	if err != nil || !ok {
		t.Fatalf("load saved collector settings: found=%t err=%v", ok, err)
	}
	return cfg
}

func TestUpgradeExternalUsageReadPreservesCollectorOverrides(t *testing.T) {
	f := newExternalCollectorFixture(t, true, 15*time.Second, true)
	saved := f.saved(t)
	saved.Collector = model.ManagerCollectorConfig{
		CollectorMode: "subscribe", Queue: "legacy", PopSide: "left", BatchSize: 9,
		PollIntervalMS: 500, TLSSkipVerify: true, TLSSkipVerifyExplicit: true,
	}
	if err := f.store.SaveManagerConfig(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	f.worker.Start(t.Context())
	startup, active := f.manager.ActiveRuntimeConfig()
	if !active || startup.CollectorMode != "http" || startup.Queue != "live" || startup.PopSide != "right" ||
		startup.BatchSize != 75 || startup.PollInterval != 15*time.Second || startup.TLSSkipVerify {
		t.Fatal("worker did not start with the six process settings")
	}
	starts := f.manager.StartCount()
	usage := usageadapter.New(f.store.SQLDB())
	waitForCondition(t, func() bool {
		at, err := usage.CollectionStartedAtMS(t.Context())
		return err == nil && at > 0
	})
	for range 2 {
		rec := f.request(t, http.MethodGet, "external/usage", "", http.StatusOK)
		got, active := f.manager.ActiveRuntimeConfig()
		if !active || got != startup || f.manager.StartCount() != starts {
			t.Fatalf("usage read replaced the startup collector: active=%t starts=%d queue=%q", active, f.manager.StartCount(), got.Queue)
		}
		if !decodeExternalUsageState(t, rec.Body.Bytes()).CollectionStarted {
			t.Fatal("usage read lost the collection start proof")
		}
	}
	if got := f.saved(t).Collector; got != saved.Collector {
		t.Fatalf("usage read changed the saved collector settings: %+v", got)
	}
}

func TestUpgradeExternalCollectorMatchesVerifiedConnection(t *testing.T) {
	const key = "process-management-key"
	saved := model.ManagerConfig{Collector: model.ManagerCollectorConfig{
		CollectorMode: "subscribe", Queue: "legacy", PopSide: "left", BatchSize: 9,
		PollIntervalMS: 500, TLSSkipVerify: true, TLSSkipVerifyExplicit: true,
	}}
	for _, tc := range []struct {
		name, processURL, targetURL, processKey string
		useProcess                              bool
	}{
		{"HTTPS default port", "https://CPA.example:443/api/", "https://cpa.example/api", " " + key + " ", true},
		{"HTTP default port", "http://CPA.example:80", "http://cpa.example", key, true},
		{"different key", "https://cpa.example", "https://cpa.example", "another-key", false},
		{"missing key", "https://cpa.example", "https://cpa.example", "", false},
		{"different host", "https://other.example", "https://cpa.example", key, false},
		{"nondefault port", "https://cpa.example:8443", "https://cpa.example", key, false},
		{"path prefix", "https://cpa.example/v0/management", "https://cpa.example", key, false},
		{"invalid URL", "https://cpa.example/../", "https://cpa.example", key, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := config.Config{
				CPAUpstreamURL: tc.processURL, ManagementKey: tc.processKey,
				CollectorMode: "http", Queue: "live", PopSide: "right", BatchSize: 75, PollInterval: 15 * time.Second,
			}
			install := freshkeyapply.ExternalInstall{BaseURL: tc.targetURL, ManagementKey: key}
			got := upgradeExternalCollectorConfig(saved, base, install)
			want := collectorsvc.RuntimeConfigFromManagerConfig(saved)
			if tc.useProcess {
				want = collector.RuntimeConfig{CollectorMode: "http", Queue: "live", PopSide: "right", BatchSize: 75, PollInterval: 15 * time.Second}
			}
			want.CPAUpstreamURL, want.ManagementKey = install.BaseURL, install.ManagementKey
			if got != want {
				t.Fatalf("collector settings or verified connection changed: mode=%q queue=%q poll=%v", got.CollectorMode, got.Queue, got.PollInterval)
			}
		})
	}
}

func TestUpgradeExternalCollectorUsesDatabasePatch(t *testing.T) {
	f := newExternalCollectorFixture(t, false, 15*time.Second, true)
	f.worker.Start(t.Context())
	f.request(t, http.MethodPatch, "cpamp/usage-service/config",
		`{"collector":{"collectorMode":"http","queue":"patched","popSide":"left","batchSize":42,"pollIntervalMs":2500,"tlsSkipVerify":true}}`, http.StatusOK)
	got, active := f.manager.ActiveRuntimeConfig()
	if !active || got.CollectorMode != "http" || got.Queue != "patched" || got.PopSide != "left" ||
		got.BatchSize != 42 || got.PollInterval != 2500*time.Millisecond || !got.TLSSkipVerify {
		t.Fatal("collector did not pick up the database patch")
	}
	starts := f.manager.StartCount()
	f.request(t, http.MethodGet, "external/usage", "", http.StatusOK)
	if current, ok := f.manager.ActiveRuntimeConfig(); !ok || current != got || f.manager.StartCount() != starts {
		t.Fatal("usage read replaced the patched collector")
	}
}

func TestUpgradeExternalCollectorRetention(t *testing.T) {
	const enable = `{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","confirmEnableStatistics":true}`
	// The mock CPA uses the default retention of 60 seconds.
	t.Run("reject before enabling statistics or saving the switch", func(t *testing.T) {
		f := newExternalCollectorFixture(t, true, time.Minute+time.Millisecond, false)
		f.upstream.mu.Lock()
		f.upstream.usageEnabled = false
		f.upstream.mu.Unlock()
		f.request(t, http.MethodPost, "external/usage", enable, http.StatusServiceUnavailable)
		f.upstream.mu.Lock()
		enabled := f.upstream.usageEnabled
		f.upstream.mu.Unlock()
		if enabled || collectorsvc.ManagerCollectorEnabled(f.saved(t)) || f.manager.StartCount() != 0 {
			t.Fatal("an invalid interval enabled statistics, persisted the switch, or started a collector")
		}
	})
	t.Run("reject before saving when CPA already records usage", func(t *testing.T) {
		f := newExternalCollectorFixture(t, true, time.Minute+time.Millisecond, false)
		f.request(t, http.MethodPost, "external/usage", enable, http.StatusServiceUnavailable)
		if collectorsvc.ManagerCollectorEnabled(f.saved(t)) || f.manager.StartCount() != 0 {
			t.Fatal("saved or started a collector that polls too slowly for the queue")
		}
	})
	t.Run("keep a running collector when its replacement would miss usage", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		f.worker.Start(t.Context())
		startup, active := f.manager.ActiveRuntimeConfig()
		if !active {
			t.Fatal("worker did not start")
		}
		starts := f.manager.StartCount()
		poll := 60001
		if _, err := f.store.PatchManagerCollectorConfig(t.Context(), model.ManagerCollectorPatch{PollIntervalMS: &poll}); err != nil {
			t.Fatal(err)
		}
		f.request(t, http.MethodGet, "external/usage", "", http.StatusServiceUnavailable)
		if current, ok := f.manager.ActiveRuntimeConfig(); !ok || current != startup || f.manager.StartCount() != starts {
			t.Fatal("invalid replacement interrupted the running collector")
		}
	})
	t.Run("reject a hot start on read", func(t *testing.T) {
		f := newExternalCollectorFixture(t, true, time.Minute+time.Millisecond, true)
		f.request(t, http.MethodGet, "external/usage", "", http.StatusServiceUnavailable)
		if f.manager.StartCount() != 0 {
			t.Fatal("started a collector that polls too slowly for the queue")
		}
	})
	t.Run("accept the exact retention interval", func(t *testing.T) {
		f := newExternalCollectorFixture(t, true, time.Minute, false)
		f.request(t, http.MethodPost, "external/usage", enable, http.StatusOK)
		if got, active := f.manager.ActiveRuntimeConfig(); !active || got.PollInterval != time.Minute {
			t.Fatal("expected the collector to start at the retention limit")
		}
		if saved := f.saved(t); !collectorsvc.ManagerCollectorEnabled(saved) || saved.Collector.PollIntervalMS != 50 {
			t.Fatal("enabling the collector must preserve the saved poll interval")
		}
	})
}

func TestUpgradeExternalCollectorRechecksSettingsAfterStatisticsWrite(t *testing.T) {
	f := newExternalCollectorFixture(t, false, 15*time.Second, false)
	f.upstream.mu.Lock()
	f.upstream.usageEnabled = false
	f.upstream.mu.Unlock()

	// Save a new interval as soon as CPA acknowledges the statistics write.
	poll := 60001
	patched := false
	ctx := cpa.WithExternalHeaderObserver(t.Context(), func(_ int, _ bool) {
		f.upstream.mu.Lock()
		enabled := f.upstream.usageEnabled
		f.upstream.mu.Unlock()
		if enabled && !patched {
			var err error
			patched, err = f.store.PatchManagerCollectorConfig(t.Context(), model.ManagerCollectorPatch{PollIntervalMS: &poll})
			if err != nil {
				t.Fatal(err)
			}
		}
	})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/ext-console/api/v2/external/usage",
		strings.NewReader(`{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","confirmEnableStatistics":true}`))
	req.Header.Set("Authorization", "Bearer "+f.adminKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	saved := f.saved(t)
	if !patched || rec.Code != http.StatusServiceUnavailable || saved.Collector.PollIntervalMS != poll ||
		collectorsvc.ManagerCollectorEnabled(saved) || f.manager.StartCount() != 0 {
		t.Fatalf("expected the new interval to block enablement: patched=%t status=%d starts=%d", patched, rec.Code, f.manager.StartCount())
	}
}

func TestUpgradeExternalCollectorPatchRejectsOverRetentionBeforePersist(t *testing.T) {
	const configPath = "cpamp/usage-service/config"

	t.Run("rejects enabled pollIntervalMs above retention before persistence and preserves running collector", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 10
		f.upstream.mu.Unlock()
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 2500
		initial.Collector.BatchSize = 17
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}
		f.worker.Start(t.Context())
		waitForCondition(t, func() bool { return f.manager.Status().Collector == "running" })
		f.request(t, http.MethodGet, "external/usage", "", http.StatusOK)

		beforeRun, ok := f.manager.ActiveRuntimeConfig()
		if !ok || beforeRun.PollInterval != 2500*time.Millisecond || beforeRun.BatchSize != 17 {
			t.Fatalf("unexpected starting runtime: active=%t poll=%v batchSize=%d", ok, beforeRun.PollInterval, beforeRun.BatchSize)
		}
		startsBefore := f.manager.StartCount()

		rec := f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`, http.StatusBadRequest)
		if !strings.Contains(rec.Body.String(), "poll_interval_exceeds_retention") {
			t.Fatalf("expected poll_interval_exceeds_retention, got %s", rec.Body.String())
		}
		savedAfter := f.saved(t)
		if savedAfter.Collector.PollIntervalMS != 2500 || savedAfter.Collector.BatchSize != 17 {
			t.Fatalf("rejected PATCH mutated SQLite: poll=%d batchSize=%d", savedAfter.Collector.PollIntervalMS, savedAfter.Collector.BatchSize)
		}
		activeAfter, active := f.manager.ActiveRuntimeConfig()
		if !active || activeAfter != beforeRun || f.manager.StartCount() != startsBefore {
			t.Fatalf("rejected PATCH altered running collector: active=%t starts=%d poll=%v batchSize=%d", active, f.manager.StartCount(), activeAfter.PollInterval, activeAfter.BatchSize)
		}
		f.request(t, http.MethodGet, "external/usage", "", http.StatusOK)

		// A valid in-retention PATCH still succeeds and updates both SQLite and runtime.
		f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":5000,"batchSize":42}}`, http.StatusOK)
		savedValid := f.saved(t)
		activeValid, active := f.manager.ActiveRuntimeConfig()
		if savedValid.Collector.PollIntervalMS != 5000 || savedValid.Collector.BatchSize != 42 ||
			!active || activeValid.PollInterval != 5000*time.Millisecond || activeValid.BatchSize != 42 {
			t.Fatalf("valid PATCH did not apply: savedPoll=%d savedBatch=%d active=%t activePoll=%v activeBatch=%d",
				savedValid.Collector.PollIntervalMS, savedValid.Collector.BatchSize, active, activeValid.PollInterval, activeValid.BatchSize)
		}
	})

	t.Run("rejects enabled=true over saved interval exceeding retention before persistence", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, false)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 10
		f.upstream.mu.Unlock()
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 15000
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}

		rec := f.request(t, http.MethodPatch, configPath, `{"enabled":true}`, http.StatusBadRequest)
		if !strings.Contains(rec.Body.String(), "poll_interval_exceeds_retention") {
			t.Fatalf("expected poll_interval_exceeds_retention, got %s", rec.Body.String())
		}
		savedAfter := f.saved(t)
		if collectorsvc.ManagerCollectorEnabled(savedAfter) || savedAfter.Collector.PollIntervalMS != 15000 {
			t.Fatalf("rejected enable PATCH persisted enabled=%v poll=%d", savedAfter.Collector.Enabled, savedAfter.Collector.PollIntervalMS)
		}
		if _, active := f.manager.ActiveRuntimeConfig(); active || f.manager.StartCount() != 0 {
			t.Fatalf("rejected enable PATCH started collector: active=%t starts=%d", active, f.manager.StartCount())
		}
		f.request(t, http.MethodGet, "external/usage", "", http.StatusOK)
	})

	t.Run("avoids unnecessary CPA probes on unrelated edits and disabled interval edits", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 10
		f.upstream.mu.Unlock()
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 2500
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}

		// Warm the one-time background plugin capability probe attached by
		// withSupportPluginHeader so it does not count against the PATCHes below.
		if f.owner != nil && f.owner.pluginCapability != nil {
			_ = f.owner.pluginCapability.capable(t.Context())
			f.owner.pluginCapability.wg.Wait()
		}

		hitsBefore := f.upstream.mgmtRequests.Load()
		f.request(t, http.MethodPatch, configPath, `{"retention":{"enabled":true,"retentionDays":21}}`, http.StatusOK)
		f.request(t, http.MethodPatch, configPath, `{"codexInspection":{"enabled":false}}`, http.StatusOK)
		f.request(t, http.MethodPatch, configPath, `{"enabled":false}`, http.StatusOK)
		// Changing pollIntervalMs while disabled does not probe CPA until re-enabled.
		f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000}}`, http.StatusOK)
		if got := f.upstream.mgmtRequests.Load() - hitsBefore; got != 0 {
			t.Fatalf("unrelated/disabled PATCHes made %d CPA requests, want 0", got)
		}
		if f.saved(t).Collector.PollIntervalMS != 15000 {
			t.Fatalf("disabled pollIntervalMs PATCH did not persist")
		}
		// Re-enabling now rejects the saved 15000ms interval before persisting enabled=true.
		f.request(t, http.MethodPatch, configPath, `{"enabled":true}`, http.StatusBadRequest)
		if collectorsvc.ManagerCollectorEnabled(f.saved(t)) {
			t.Fatal("re-enable over 15000ms persisted enabled=true")
		}
	})

	t.Run("latched credential refusal makes zero CPA calls and preserves refusal response", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 10
		f.upstream.rejectAuth = true
		f.upstream.mu.Unlock()
		// Latch refusal via GET external/usage.
		f.request(t, http.MethodGet, "external/usage", "", http.StatusConflict)
		if _, active := f.manager.ActiveRuntimeConfig(); active {
			t.Fatal("expected collector stopped after refusal")
		}
		hitsBefore := f.upstream.mgmtRequests.Load()
		startsBefore := f.manager.StartCount()

		f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000}}`, http.StatusOK)
		f.request(t, http.MethodPatch, configPath, `{"enabled":true}`, http.StatusOK)

		if got := f.upstream.mgmtRequests.Load() - hitsBefore; got != 0 {
			t.Fatalf("PATCHes under latched refusal sent %d CPA requests, want 0", got)
		}
		if f.manager.StartCount() != startsBefore {
			t.Fatalf("PATCHes under latched refusal started collector: starts=%d want %d", f.manager.StartCount(), startsBefore)
		}
	})
}

func TestUpgradeExternalRebindStopsOldCredentialCollectorOnInvalidCadence(t *testing.T) {
	// Start in SourceEnv mode with a valid process cadence (500ms <= 1s retention)
	// while saved SQLite carries an invalid replacement cadence (5000ms > 1s retention).
	f := newExternalCollectorFixture(t, true, 500*time.Millisecond, true)
	f.upstream.mu.Lock()
	f.upstream.retentionSeconds = 1
	f.upstream.mu.Unlock()
	saved := f.saved(t)
	saved.Collector.PollIntervalMS = 5000
	if err := f.store.SaveManagerConfig(t.Context(), saved); err != nil {
		t.Fatal(err)
	}

	f.worker.Start(t.Context())
	waitForCondition(t, func() bool {
		return f.upstream.queueOKPolls.Load() > 0 && f.manager.Status().Collector == "running"
	})
	waitForCondition(t, func() bool {
		return decodeExternalUsageState(t, f.request(t, http.MethodGet, "external/usage", "", http.StatusOK).Body.Bytes()).CollectionStarted
	})

	beforeRun, ok := f.manager.ActiveRuntimeConfig()
	if !ok || beforeRun.PollInterval != 500*time.Millisecond {
		t.Fatalf("unexpected startup runtime: active=%t poll=%v", ok, beforeRun.PollInterval)
	}
	startsBefore := f.manager.StartCount()

	// Wait for a fresh poll tick so the next 500ms poll is a full interval away,
	// ensuring rebind itself stops the old run rather than a coincidental 401.
	prevPolls := f.upstream.queueOKPolls.Load()
	waitForCondition(t, func() bool { return f.upstream.queueOKPolls.Load() > prevPolls })

	newKey := strings.Repeat("b", 64)
	f.upstream.mu.Lock()
	f.upstream.management = newKey
	f.upstream.mu.Unlock()

	body, err := json.Marshal(map[string]string{
		"requestId":     strings.Repeat("f", 32),
		"managementKey": newKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	rebindRec := f.request(t, http.MethodPost, "external/rebind", string(body), http.StatusOK)
	if !strings.Contains(rebindRec.Body.String(), `"status":"rebound"`) {
		t.Fatalf("unexpected rebind response: %s", rebindRec.Body.String())
	}
	if f.saved(t).CPAConnection.ManagementKey != newKey {
		t.Fatal("rebind did not persist rotated management key")
	}

	// Old-credential collector must be stopped immediately before the next poll,
	// and no invalid replacement collector may be started.
	if activeCfg, active := f.manager.ActiveRuntimeConfig(); active {
		t.Fatalf("old-credential collector stayed active after rebind: mode=%q poll=%v", activeCfg.CollectorMode, activeCfg.PollInterval)
	}
	if got := f.manager.Status().Collector; got != "stopped" {
		t.Fatalf("collector status after invalid-cadence rebind = %q, want stopped", got)
	}
	if f.manager.StartCount() != startsBefore {
		t.Fatalf("invalid replacement started on rebind: starts=%d want %d", f.manager.StartCount(), startsBefore)
	}

	// Wait past the next 500ms tick to verify the stopped run sends zero old-key polls.
	time.Sleep(700 * time.Millisecond)
	if got := f.upstream.queueAuthPolls.Load(); got != 0 {
		t.Fatalf("old-credential collector sent %d queue polls after rotation, want 0", got)
	}
	if f.manager.StartCount() != startsBefore {
		t.Fatalf("unexpected collector restart during idle window: starts=%d want %d", f.manager.StartCount(), startsBefore)
	}
}

func TestUpgradeExternalEnablePreservesConcurrentCollectorPatch(t *testing.T) {
	f := newExternalCollectorFixture(t, false, 15*time.Second, false)
	f.upstream.mu.Lock()
	f.upstream.usageEnabled = false
	f.upstream.mu.Unlock()

	// Land an unrelated collector PATCH while CPA acknowledges enabling statistics.
	var patchRec *httptest.ResponseRecorder
	ctx := cpa.WithExternalHeaderObserver(t.Context(), func(_ int, _ bool) {
		f.upstream.mu.Lock()
		enabled := f.upstream.usageEnabled
		f.upstream.mu.Unlock()
		if enabled && patchRec == nil {
			patchRec = f.do(http.MethodPatch, "cpamp/usage-service/config", `{"collector":{"batchSize":42}}`)
		}
	})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/ext-console/api/v2/external/usage",
		strings.NewReader(`{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","confirmEnableStatistics":true}`))
	req.Header.Set("Authorization", "Bearer "+f.adminKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if patchRec == nil || patchRec.Code != http.StatusOK {
		code := 0
		body := ""
		if patchRec != nil {
			code, body = patchRec.Code, patchRec.Body.String()
		}
		t.Fatalf("concurrent collector PATCH: status=%d body=%s, want 200", code, body)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("POST external/usage: status=%d body=%s", rec.Code, rec.Body.String())
	}
	saved := f.saved(t)
	if !collectorsvc.ManagerCollectorEnabled(saved) || saved.Collector.BatchSize != 42 {
		t.Fatalf("enable overwrote concurrent PATCH: enabled=%v batchSize=%d", saved.Collector.Enabled, saved.Collector.BatchSize)
	}
	activeCfg, active := f.manager.ActiveRuntimeConfig()
	if !active || activeCfg.BatchSize != 42 {
		t.Fatalf("collector did not start with concurrently patched batchSize=42: active=%t batchSize=%d poll=%v", active, activeCfg.BatchSize, activeCfg.PollInterval)
	}
}

func TestUpgradeExternalCollectorConcurrentEnableAndOverRetentionPatchStayConsistent(t *testing.T) {
	const configPath = "cpamp/usage-service/config"

	newDisabledFixture := func(t *testing.T) *externalCollectorFixture {
		t.Helper()
		f := newExternalCollectorFixture(t, false, 15*time.Second, false)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 10
		f.upstream.mu.Unlock()
		saved := f.saved(t)
		saved.Collector.PollIntervalMS = 2500
		saved.Collector.BatchSize = 17
		if err := f.store.SaveManagerConfig(t.Context(), saved); err != nil {
			t.Fatal(err)
		}
		return f
	}

	assertConsistent := func(t *testing.T, f *externalCollectorFixture, enableCode, editCode int) {
		t.Helper()
		saved := f.saved(t).Collector
		activeCfg, active := f.manager.ActiveRuntimeConfig()
		on := collectorsvc.ManagerCollectorEnabled(f.saved(t))
		if enableCode == http.StatusOK && editCode == http.StatusBadRequest &&
			on && active && saved.PollIntervalMS == 2500 && saved.BatchSize == 17 && activeCfg.PollInterval == 2500*time.Millisecond {
			return
		}
		if editCode == http.StatusOK && (enableCode == http.StatusBadRequest || enableCode == http.StatusServiceUnavailable) &&
			!on && !active && saved.PollIntervalMS == 15000 && saved.BatchSize == 42 {
			return
		}
		t.Fatalf("inconsistent concurrent enable/PATCH outcome: enable=%d edit=%d enabled=%t active=%t savedPoll=%d savedBatch=%d activePoll=%v",
			enableCode, editCode, on, active, saved.PollIntervalMS, saved.BatchSize, activeCfg.PollInterval)
	}

	// Deterministic interleaving 1: enable holds collectorMutationMu and commits enabled=true
	// while a disabled-mode PATCH {"collector":{"pollIntervalMs":15000,"batchSize":42}} waits;
	// once unlocked, the PATCH re-reads enabled=true, probes CPA, and returns 400 without writing.
	t.Run("waiting disabled PATCH sees enabled=true after mutation lock release and rejects 400", func(t *testing.T) {
		f := newDisabledFixture(t)
		lockRequested := make(chan struct{}, 1)
		f.owner.appCtx.ManagerConfigService.SetCollectorMutationGuard(&managerconfigsvc.CollectorMutationGuard{
			Lock: func() func() {
				select {
				case lockRequested <- struct{}{}:
				default:
				}
				f.owner.collectorMutationMu.Lock()
				return f.owner.collectorMutationMu.Unlock
			},
			Probe: f.owner.probeExternalCollectorRetention,
		})

		f.owner.collectorMutationMu.Lock()

		editDone := make(chan int, 1)
		go func() {
			editDone <- f.do(http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`).Code
		}()

		select {
		case <-lockRequested:
		case <-time.After(5 * time.Second):
			f.owner.collectorMutationMu.Unlock()
			t.Fatal("waiting PATCH did not reach collectorMutationMu")
		}
		if _, err := f.store.PatchManagerCollectorEnabled(t.Context(), true); err != nil {
			f.owner.collectorMutationMu.Unlock()
			t.Fatal(err)
		}
		f.owner.collectorMutationMu.Unlock()

		select {
		case code := <-editDone:
			if code != http.StatusBadRequest {
				t.Fatalf("waiting PATCH returned %d, want 400", code)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("waiting PATCH deadlocked or timed out")
		}
		saved := f.saved(t).Collector
		if !collectorsvc.ManagerCollectorEnabled(f.saved(t)) || saved.PollIntervalMS != 2500 || saved.BatchSize != 17 {
			t.Fatalf("rejected PATCH mutated SQLite: enabled=%v poll=%d batch=%d", saved.Enabled, saved.PollIntervalMS, saved.BatchSize)
		}
	})

	// Deterministic interleaving 2: over-retention PATCH lands while PATCH enabled=true
	// is probing CPA and before it acquires collectorMutationMu; PATCH enabled=true
	// re-reads the new 15000ms interval inside collectorMutationMu and rejects with 400.
	t.Run("PATCH enabled=true re-reads over-retention interval written during CPA probe and rejects 400", func(t *testing.T) {
		f := newDisabledFixture(t)
		var edited atomic.Bool
		editCh := make(chan *httptest.ResponseRecorder, 1)
		f.upstream.mu.Lock()
		f.upstream.onConfigGet = func() {
			if edited.CompareAndSwap(false, true) {
				editCh <- f.do(http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`)
			}
		}
		f.upstream.mu.Unlock()
		rec := f.do(http.MethodPatch, configPath, `{"enabled":true}`)
		select {
		case editRec := <-editCh:
			if editRec.Code != http.StatusOK {
				t.Fatalf("concurrent disabled PATCH returned %d, want 200: %s", editRec.Code, editRec.Body.String())
			}
			assertConsistent(t, f, rec.Code, editRec.Code)
		default:
			t.Fatal("mock CPA did not inject concurrent over-retention PATCH")
		}
	})

	// Concurrent HTTP stress for both POST /external/usage and PATCH {"enabled":true}.
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run("concurrent_"+method, func(t *testing.T) {
			for range 4 {
				f := newDisabledFixture(t)
				var path, body string
				if method == http.MethodPost {
					path = "external/usage"
					body = `{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","confirmEnableStatistics":true}`
				} else {
					path = configPath
					body = `{"enabled":true}`
				}
				start := make(chan struct{})
				enableDone := make(chan int, 1)
				editDone := make(chan int, 1)
				go func() {
					<-start
					enableDone <- f.do(method, path, body).Code
				}()
				go func() {
					<-start
					editDone <- f.do(http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`).Code
				}()
				close(start)
				enableCode := <-enableDone
				editCode := <-editDone
				assertConsistent(t, f, enableCode, editCode)
			}
		})
	}
}

func TestUpgradeExternalCollectorPatchReprobesAcrossConcurrentRebind(t *testing.T) {
	const configPath = "cpamp/usage-service/config"

	t.Run("latched refusal probe becomes stale after concurrent rebind and rejects over-retention PATCH", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 10
		f.upstream.mu.Unlock()
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 2500
		initial.Collector.BatchSize = 17
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}
		f.worker.Start(t.Context())
		waitForCondition(t, func() bool { return f.manager.Status().Collector == "running" })

		// Latch a 401 refusal on the initial credential.
		f.upstream.mu.Lock()
		f.upstream.rejectAuth = true
		f.upstream.mu.Unlock()
		f.request(t, http.MethodGet, "external/usage", "", http.StatusConflict)

		probeReturned := make(chan struct{})
		proceedToLock := make(chan struct{})
		var releaseOnce sync.Once
		releaseBarrier := func() { releaseOnce.Do(func() { close(proceedToLock) }) }
		t.Cleanup(releaseBarrier)
		var probeCalls atomic.Int32
		f.owner.appCtx.ManagerConfigService.SetCollectorMutationGuard(&managerconfigsvc.CollectorMutationGuard{
			Lock: func() func() {
				f.owner.collectorMutationMu.Lock()
				return f.owner.collectorMutationMu.Unlock
			},
			Probe: func(ctx context.Context) (func(context.Context, *int) error, error) {
				fn, err := f.owner.probeExternalCollectorRetention(ctx)
				if probeCalls.Add(1) == 1 {
					close(probeReturned)
					select {
					case <-proceedToLock:
					case <-ctx.Done():
					}
				}
				return fn, err
			},
		})

		patchRes := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			patchRes <- f.do(http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`)
		}()

		select {
		case <-probeReturned:
		case <-time.After(5 * time.Second):
			t.Fatal("PATCH probe did not reach barrier")
		}

		// Concurrent rebind clears refusal on a new key and starts a healthy 2500ms collector.
		newKey := strings.Repeat("c", 64)
		f.upstream.mu.Lock()
		f.upstream.rejectAuth = false
		f.upstream.management = newKey
		f.upstream.mu.Unlock()
		rebindBody, err := json.Marshal(map[string]string{
			"requestId":     strings.Repeat("1", 32),
			"managementKey": newKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		f.request(t, http.MethodPost, "external/rebind", string(rebindBody), http.StatusOK)
		waitForCondition(t, func() bool {
			cfg, ok := f.manager.ActiveRuntimeConfig()
			return ok && cfg.ManagementKey == newKey && cfg.PollInterval == 2500*time.Millisecond
		})
		startsAfterRebind := f.manager.StartCount()

		releaseBarrier()
		var rec *httptest.ResponseRecorder
		select {
		case rec = <-patchRes:
		case <-time.After(5 * time.Second):
			t.Fatal("PATCH deadlocked or timed out after concurrent rebind")
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "poll_interval_exceeds_retention") {
			t.Fatalf("stale-refusal PATCH returned %d %s, want 400 poll_interval_exceeds_retention", rec.Code, rec.Body.String())
		}
		if probeCalls.Load() < 2 {
			t.Fatalf("expected re-probe after concurrent rebind, got %d probe calls", probeCalls.Load())
		}
		savedAfter := f.saved(t).Collector
		if savedAfter.PollIntervalMS != 2500 || savedAfter.BatchSize != 17 {
			t.Fatalf("stale PATCH mutated SQLite: poll=%d batch=%d", savedAfter.PollIntervalMS, savedAfter.BatchSize)
		}
		activeAfter, active := f.manager.ActiveRuntimeConfig()
		if !active || activeAfter.ManagementKey != newKey || activeAfter.PollInterval != 2500*time.Millisecond || f.manager.StartCount() != startsAfterRebind {
			t.Fatalf("stale PATCH disturbed healthy rebound collector: active=%t poll=%v starts=%d want %d", active, activeAfter.PollInterval, f.manager.StartCount(), startsAfterRebind)
		}
		f.request(t, http.MethodGet, "external/usage", "", http.StatusOK)
	})

	t.Run("PATCH enabled=true reprobes after concurrent rebind lowers retention and rejects 400", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, false)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 60
		f.upstream.mu.Unlock()
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 15000
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}

		probeReturned := make(chan struct{})
		proceedToLock := make(chan struct{})
		var releaseOnce sync.Once
		releaseBarrier := func() { releaseOnce.Do(func() { close(proceedToLock) }) }
		t.Cleanup(releaseBarrier)
		var probeCalls atomic.Int32
		f.owner.appCtx.ManagerConfigService.SetCollectorMutationGuard(&managerconfigsvc.CollectorMutationGuard{
			Lock: func() func() {
				f.owner.collectorMutationMu.Lock()
				return f.owner.collectorMutationMu.Unlock
			},
			Probe: func(ctx context.Context) (func(context.Context, *int) error, error) {
				fn, err := f.owner.probeExternalCollectorRetention(ctx)
				if probeCalls.Add(1) == 1 {
					close(probeReturned)
					select {
					case <-proceedToLock:
					case <-ctx.Done():
					}
				}
				return fn, err
			},
		})

		enableRes := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			enableRes <- f.do(http.MethodPatch, configPath, `{"enabled":true}`)
		}()

		select {
		case <-probeReturned:
		case <-time.After(5 * time.Second):
			t.Fatal("PATCH enabled=true probe did not reach barrier")
		}

		newKey := strings.Repeat("d", 64)
		f.upstream.mu.Lock()
		f.upstream.management = newKey
		f.upstream.retentionSeconds = 10
		f.upstream.mu.Unlock()
		rebindBody, err := json.Marshal(map[string]string{
			"requestId":     strings.Repeat("2", 32),
			"managementKey": newKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		f.request(t, http.MethodPost, "external/rebind", string(rebindBody), http.StatusOK)

		releaseBarrier()
		var rec *httptest.ResponseRecorder
		select {
		case rec = <-enableRes:
		case <-time.After(5 * time.Second):
			t.Fatal("PATCH enabled=true deadlocked or timed out after concurrent rebind")
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "poll_interval_exceeds_retention") {
			t.Fatalf("stale-probe enable returned %d %s, want 400 poll_interval_exceeds_retention", rec.Code, rec.Body.String())
		}
		if probeCalls.Load() < 2 {
			t.Fatalf("expected re-probe after concurrent rebind, got %d probe calls", probeCalls.Load())
		}
		if collectorsvc.ManagerCollectorEnabled(f.saved(t)) || f.manager.StartCount() != 0 {
			t.Fatalf("stale-probe enable persisted enabled=true or started collector: enabled=%t starts=%d", collectorsvc.ManagerCollectorEnabled(f.saved(t)), f.manager.StartCount())
		}
	})

	t.Run("same-key reverify between Probe and Lock forces reprobe and rejects over-retention PATCH", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		f.upstream.mu.Lock()
		f.upstream.retentionSeconds = 10
		f.upstream.mu.Unlock()
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 2500
		initial.Collector.BatchSize = 17
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}
		origKey := initial.CPAConnection.ManagementKey
		f.upstream.mu.Lock()
		f.upstream.rejectAuth = true
		f.upstream.mu.Unlock()
		f.request(t, http.MethodGet, "external/usage", "", http.StatusConflict)

		probeReturned := make(chan struct{})
		proceedToLock := make(chan struct{})
		var releaseOnce sync.Once
		releaseBarrier := func() { releaseOnce.Do(func() { close(proceedToLock) }) }
		t.Cleanup(releaseBarrier)
		var probeCalls atomic.Int32
		f.owner.appCtx.ManagerConfigService.SetCollectorMutationGuard(&managerconfigsvc.CollectorMutationGuard{
			Lock: func() func() {
				f.owner.collectorMutationMu.Lock()
				return f.owner.collectorMutationMu.Unlock
			},
			Probe: func(ctx context.Context) (func(context.Context, *int) error, error) {
				fn, err := f.owner.probeExternalCollectorRetention(ctx)
				if probeCalls.Add(1) == 1 {
					close(probeReturned)
					select {
					case <-proceedToLock:
					case <-ctx.Done():
					}
				}
				return fn, err
			},
		})

		patchRes := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			patchRes <- f.do(http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`)
		}()
		select {
		case <-probeReturned:
		case <-time.After(5 * time.Second):
			t.Fatal("PATCH probe did not reach barrier")
		}

		// Same-key reverify clears the refusal and starts the healthy 2500ms collector.
		f.upstream.mu.Lock()
		f.upstream.rejectAuth = false
		f.upstream.mu.Unlock()
		reverifyBody, err := json.Marshal(map[string]string{
			"requestId":     strings.Repeat("4", 32),
			"managementKey": origKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		recRev := f.request(t, http.MethodPost, "external/rebind", string(reverifyBody), http.StatusOK)
		if !strings.Contains(recRev.Body.String(), `"status":"reverified"`) {
			t.Fatalf("expected reverified status, got %s", recRev.Body.String())
		}
		releaseBarrier()

		rec := waitRecorder(t, patchRes, "same-key reverify PATCH")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "poll_interval_exceeds_retention") {
			t.Fatalf("PATCH after same-key reverify returned %d %s, want 400 poll_interval_exceeds_retention", rec.Code, rec.Body.String())
		}
		if probeCalls.Load() < 2 {
			t.Fatalf("expected reprobe after same-key reverify, got %d probe calls", probeCalls.Load())
		}
		if f.saved(t).Collector.PollIntervalMS != 2500 {
			t.Fatalf("rejected PATCH mutated SQLite: poll=%d", f.saved(t).Collector.PollIntervalMS)
		}
	})

	t.Run("same-key reverify without refusal change invalidates healthy probe for pollIntervalMs and enabled=true", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			enabled     bool
			initialPoll int
			body        string
		}{
			{
				name:        "pollIntervalMs_patch",
				enabled:     true,
				initialPoll: 2500,
				body:        `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`,
			},
			{
				name:        "enabled_true_patch",
				enabled:     false,
				initialPoll: 15000,
				body:        `{"enabled":true}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newExternalCollectorFixture(t, false, 15*time.Second, tc.enabled)
				f.upstream.mu.Lock()
				f.upstream.retentionSeconds = 60
				f.upstream.mu.Unlock()
				initial := f.saved(t)
				initial.Collector.PollIntervalMS = tc.initialPoll
				initial.Collector.BatchSize = 17
				if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
					t.Fatal(err)
				}
				origKey := initial.CPAConnection.ManagementKey

				probeReturned := make(chan struct{})
				proceedToLock := make(chan struct{})
				var releaseOnce sync.Once
				releaseBarrier := func() { releaseOnce.Do(func() { close(proceedToLock) }) }
				t.Cleanup(releaseBarrier)
				var probeCalls atomic.Int32
				f.owner.appCtx.ManagerConfigService.SetCollectorMutationGuard(&managerconfigsvc.CollectorMutationGuard{
					Lock: func() func() {
						f.owner.collectorMutationMu.Lock()
						return f.owner.collectorMutationMu.Unlock
					},
					Probe: func(ctx context.Context) (func(context.Context, *int) error, error) {
						fn, err := f.owner.probeExternalCollectorRetention(ctx)
						if probeCalls.Add(1) == 1 {
							close(probeReturned)
							select {
							case <-proceedToLock:
							case <-ctx.Done():
							}
						}
						return fn, err
					},
				})

				patchRes := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					patchRes <- f.do(http.MethodPatch, configPath, tc.body)
				}()
				select {
				case <-probeReturned:
				case <-time.After(5 * time.Second):
					t.Fatal("PATCH probe did not reach barrier")
				}

				// Upstream retention lowers while refusal remains false, followed by a same-key reverify.
				f.upstream.mu.Lock()
				f.upstream.retentionSeconds = 10
				f.upstream.mu.Unlock()
				reverifyBody, err := json.Marshal(map[string]string{
					"requestId":     strings.Repeat("7", 32),
					"managementKey": origKey,
				})
				if err != nil {
					t.Fatal(err)
				}
				recRev := f.request(t, http.MethodPost, "external/rebind", string(reverifyBody), http.StatusOK)
				if !strings.Contains(recRev.Body.String(), `"status":"reverified"`) {
					t.Fatalf("expected reverified status, got %s", recRev.Body.String())
				}

				releaseBarrier()
				rec := waitRecorder(t, patchRes, tc.name)
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "poll_interval_exceeds_retention") {
					t.Fatalf("%s after unchanged-refusal reverify returned %d %s, want 400 poll_interval_exceeds_retention", tc.name, rec.Code, rec.Body.String())
				}
				if probeCalls.Load() < 2 {
					t.Fatalf("%s expected reprobe after same-key reverify, got %d probe calls", tc.name, probeCalls.Load())
				}
				savedAfter := f.saved(t)
				if savedAfter.Collector.PollIntervalMS != tc.initialPoll || savedAfter.Collector.BatchSize != 17 || collectorsvc.ManagerCollectorEnabled(savedAfter) != tc.enabled {
					t.Fatalf("%s mutated SQLite: poll=%d batch=%d enabled=%t", tc.name, savedAfter.Collector.PollIntervalMS, savedAfter.Collector.BatchSize, collectorsvc.ManagerCollectorEnabled(savedAfter))
				}
				if !tc.enabled && f.manager.StartCount() != 0 {
					t.Fatalf("rejected enabled=true started collector: starts=%d", f.manager.StartCount())
				}
			})
		}
	})

	t.Run("rebind and reverify cannot commit between PATCH snapshot validation and SQLite persistence", func(t *testing.T) {
		for _, rotating := range []bool{true, false} {
			name := "same_key_reverify"
			if rotating {
				name = "rotating_rebind"
			}
			t.Run(name, func(t *testing.T) {
				f := newExternalCollectorFixture(t, false, 15*time.Second, true)
				f.upstream.mu.Lock()
				f.upstream.retentionSeconds = 10
				f.upstream.mu.Unlock()
				initial := f.saved(t)
				initial.Collector.PollIntervalMS = 2500
				if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
					t.Fatal(err)
				}
				origKey := initial.CPAConnection.ManagementKey
				f.upstream.mu.Lock()
				f.upstream.rejectAuth = true
				f.upstream.mu.Unlock()
				f.request(t, http.MethodGet, "external/usage", "", http.StatusConflict)

				validatedInsideLock := make(chan struct{})
				proceedToPersist := make(chan struct{})
				var releaseOnce sync.Once
				releasePersist := func() { releaseOnce.Do(func() { close(proceedToPersist) }) }
				t.Cleanup(releasePersist)
				var patchInsideLock atomic.Bool
				var overlapDetected atomic.Bool
				var rebindEnteredLock atomic.Bool
				var pollSeenByRebind atomic.Int32
				f.owner.appCtx.ManagerConfigService.SetCollectorMutationGuard(&managerconfigsvc.CollectorMutationGuard{
					Lock: func() func() {
						f.owner.collectorMutationMu.Lock()
						patchInsideLock.Store(true)
						return func() {
							patchInsideLock.Store(false)
							f.owner.collectorMutationMu.Unlock()
						}
					},
					Probe: func(ctx context.Context) (func(context.Context, *int) error, error) {
						fn, err := f.owner.probeExternalCollectorRetention(ctx)
						if err != nil || fn == nil {
							return fn, err
						}
						return func(checkCtx context.Context, poll *int) error {
							if err := fn(checkCtx, poll); err != nil {
								return err
							}
							close(validatedInsideLock)
							select {
							case <-proceedToPersist:
							case <-checkCtx.Done():
							}
							return nil
						}, nil
					},
				})

				patchDone := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					patchDone <- f.do(http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000}}`)
				}()

				select {
				case <-validatedInsideLock:
				case <-time.After(5 * time.Second):
					t.Fatal("PATCH did not reach post-validation/pre-persist barrier")
				}

				// Launch rebind/reverify while PATCH holds collectorMutationMu between validate and commit.
				targetKey := origKey
				if rotating {
					targetKey = strings.Repeat("b", 64)
				}
				f.upstream.mu.Lock()
				f.upstream.rejectAuth = false
				f.upstream.management = targetKey
				f.upstream.mu.Unlock()
				rebindBody, err := json.Marshal(map[string]string{
					"requestId":     strings.Repeat("5", 32),
					"managementKey": targetKey,
				})
				if err != nil {
					t.Fatal(err)
				}
				rebindAtCommitLock := make(chan struct{}, 1)
				f.owner.testBeforeRebindCommitLock = func() {
					select {
					case rebindAtCommitLock <- struct{}{}:
					default:
					}
				}
				f.owner.testOnRebindCommitLocked = func() {
					if patchInsideLock.Load() {
						overlapDetected.Store(true)
					}
					rebindEnteredLock.Store(true)
					if cfg, ok, err := f.store.LoadManagerConfig(t.Context()); err == nil && ok {
						pollSeenByRebind.Store(int32(cfg.Collector.PollIntervalMS))
					}
				}
				t.Cleanup(func() {
					f.owner.testBeforeRebindCommitLock = nil
					f.owner.testOnRebindCommitLocked = nil
				})

				rebindDone := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					rebindDone <- f.do(http.MethodPost, "external/rebind", string(rebindBody))
				}()
				select {
				case <-rebindAtCommitLock:
				case <-time.After(5 * time.Second):
					t.Fatal("rebind did not reach collectorMutationMu commit boundary")
				}
				// Deterministically release PATCH once rebind has reached the exact lock boundary;
				// rebind must not overlap with PATCH's critical section and must observe PATCH's
				// persisted 15000ms value upon entering the lock.
				releasePersist()
				pRec := waitRecorder(t, patchDone, "serialized PATCH")
				rRec := waitRecorder(t, rebindDone, "serialized rebind")
				if pRec.Code != http.StatusOK || rRec.Code != http.StatusOK {
					t.Fatalf("expected serialized 200 outcomes: patch=%d (%s) rebind=%d (%s)", pRec.Code, pRec.Body.String(), rRec.Code, rRec.Body.String())
				}
				if overlapDetected.Load() {
					t.Fatal("rebind entered commit critical section while PATCH still held collectorMutationMu")
				}
				if !rebindEnteredLock.Load() {
					t.Fatal("rebind did not execute commit lock hook")
				}
				if got := pollSeenByRebind.Load(); got != 15000 {
					t.Fatalf("rebind observed pollIntervalMs=%d at commit lock entry, want 15000 committed by PATCH first", got)
				}
				// Because PATCH committed 15000ms BEFORE rebind ran reconcile, rebind sees 15000ms > 10s
				// and refuses to start an invalid collector.
				if activeCfg, active := f.manager.ActiveRuntimeConfig(); active {
					t.Fatalf("invalid collector started after serialized PATCH+rebind: poll=%v", activeCfg.PollInterval)
				}
			})
		}
	})

	t.Run("exhausted stale reprobes return 409 collector_probe_stale without mutating SQLite", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 2500
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}
		var probeCalls atomic.Int32
		f.owner.appCtx.ManagerConfigService.SetCollectorMutationGuard(&managerconfigsvc.CollectorMutationGuard{
			Lock: func() func() {
				f.owner.collectorMutationMu.Lock()
				return f.owner.collectorMutationMu.Unlock
			},
			Probe: func(context.Context) (func(context.Context, *int) error, error) {
				probeCalls.Add(1)
				return func(context.Context, *int) error {
					return managerconfigsvc.ErrCollectorProbeStale
				}, nil
			},
		})
		rec := f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":5000}}`, http.StatusConflict)
		if !strings.Contains(rec.Body.String(), "collector_probe_stale") {
			t.Fatalf("exhausted stale PATCH = %s, want collector_probe_stale", rec.Body.String())
		}
		if got := probeCalls.Load(); got != 3 {
			t.Fatalf("expected exact 3 bounded probe attempts, got %d", got)
		}
		if f.saved(t).Collector.PollIntervalMS != 2500 {
			t.Fatalf("exhausted stale PATCH mutated SQLite: poll=%d", f.saved(t).Collector.PollIntervalMS)
		}
	})
}

func TestUpgradeExternalRebindStopsOldCredentialCollectorWhenReconcileFailsOrCancelled(t *testing.T) {
	t.Run("stops old-credential collector before replacement CPA probe even when reconcile fails 500", func(t *testing.T) {
		f := newExternalCollectorFixture(t, true, 500*time.Millisecond, true)
		f.worker.Start(t.Context())
		waitForCondition(t, func() bool { return f.manager.Status().Collector == "running" })
		prevPolls := f.upstream.queueOKPolls.Load()
		waitForCondition(t, func() bool { return f.upstream.queueOKPolls.Load() > prevPolls })
		oldRunID := f.manager.StartCount()
		oldCfg, active := f.manager.ActiveRunConfig(oldRunID)
		if !active {
			t.Fatalf("expected initial run %d to be active", oldRunID)
		}
		oldKey := oldCfg.ManagementKey

		newKey := strings.Repeat("e", 64)
		var configGets atomic.Int32
		var oldRunActiveAtReconcileProbe atomic.Bool
		oldRunActiveAtReconcileProbe.Store(true)
		// Keep oldKey accepted with 200 OK on the queue route so the old collector
		// cannot self-stop on 401; only stopMismatchedExternalCollector can cancel it.
		f.upstream.mu.Lock()
		f.upstream.management = newKey
		f.upstream.extraQueueKey = oldKey
		f.upstream.onConfigGet = func() {
			if configGets.Add(1) == 2 {
				// First GET inside post-commit reconcile: prove old run was ALREADY cancelled
				// before reconcile contacted CPA, then fail the reconcile probe with 500.
				_, stillActive := f.manager.ActiveRunConfig(oldRunID)
				oldRunActiveAtReconcileProbe.Store(stillActive)
				f.upstream.mu.Lock()
				f.upstream.failConfig = true
				f.upstream.mu.Unlock()
			}
		}
		f.upstream.mu.Unlock()

		body, err := json.Marshal(map[string]string{
			"requestId":     strings.Repeat("3", 32),
			"managementKey": newKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		f.request(t, http.MethodPost, "external/rebind", string(body), http.StatusOK)
		if configGets.Load() < 2 {
			t.Fatalf("expected pre-commit + post-commit config probes, got %d", configGets.Load())
		}
		if oldRunActiveAtReconcileProbe.Load() {
			t.Fatalf("old-credential run %d was still active when post-commit reconcile started probing CPA", oldRunID)
		}
		if _, stillActive := f.manager.ActiveRunConfig(oldRunID); stillActive {
			t.Fatalf("old-credential run %d remained active after failing reconcile", oldRunID)
		}
		if activeCfg, active := f.manager.ActiveRuntimeConfig(); active {
			t.Fatalf("collector stayed active after failing reconcile: poll=%v", activeCfg.PollInterval)
		}
		if f.manager.StartCount() != oldRunID {
			t.Fatalf("unexpected collector restart: starts=%d want %d", f.manager.StartCount(), oldRunID)
		}
		if got := f.upstream.queueAuthPolls.Load(); got != 0 {
			t.Fatalf("unexpected %d auth-rejected queue polls (old collector may have self-stopped instead of explicit stop)", got)
		}
		// Drain any in-flight HTTP request already on the wire before asserting no new old-key polls arrive.
		if err := f.manager.StopAndWait(t.Context()); err != nil {
			t.Fatalf("StopAndWait after explicit stop: %v", err)
		}
		oldPollsAfterStop := f.upstream.extraQueueKeyPolls.Load()
		time.Sleep(650 * time.Millisecond)
		if got := f.upstream.extraQueueKeyPolls.Load(); got != oldPollsAfterStop {
			t.Fatalf("stopped old-credential run sent %d new queue polls after rotation, want 0", got-oldPollsAfterStop)
		}
		if got := f.upstream.queueAuthPolls.Load(); got != 0 {
			t.Fatalf("unexpected %d auth-rejected queue polls after stop", got)
		}
	})

	t.Run("real rebind handler stops old-credential collector and finishes detached reconcile when request cancels after commit", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 500*time.Millisecond, true)
		saved := f.saved(t)
		saved.Collector.PollIntervalMS = 500
		if err := f.store.SaveManagerConfig(t.Context(), saved); err != nil {
			t.Fatal(err)
		}
		f.worker.Start(t.Context())
		waitForCondition(t, func() bool { return f.manager.Status().Collector == "running" })
		prevPolls := f.upstream.queueOKPolls.Load()
		waitForCondition(t, func() bool { return f.upstream.queueOKPolls.Load() > prevPolls })
		oldRunID := f.manager.StartCount()
		oldCfg, active := f.manager.ActiveRunConfig(oldRunID)
		if !active {
			t.Fatalf("expected initial run %d to be active", oldRunID)
		}
		oldKey := oldCfg.ManagementKey

		newKey := strings.Repeat("9", 64)
		reqCtx, cancelReq := context.WithCancel(t.Context())
		defer cancelReq()

		var configGets atomic.Int32
		var oldRunActiveBeforeReconcileProbe atomic.Bool
		oldRunActiveBeforeReconcileProbe.Store(true)
		// Keep oldKey accepted with 200 OK on the queue route so only explicit cancellation can stop oldRunID.
		f.upstream.mu.Lock()
		f.upstream.management = newKey
		f.upstream.extraQueueKey = oldKey
		f.upstream.onConfigGet = func() {
			if configGets.Add(1) == 2 {
				// Rebind has already committed and explicitly stopped oldRunID.
				// Cancel the client request mid-reconcile and verify detached reconcile still completes.
				_, stillActive := f.manager.ActiveRunConfig(oldRunID)
				oldRunActiveBeforeReconcileProbe.Store(stillActive)
				cancelReq()
			}
		}
		f.upstream.mu.Unlock()

		body, err := json.Marshal(map[string]string{
			"requestId":     strings.Repeat("6", 32),
			"managementKey": newKey,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(reqCtx, http.MethodPost, "/ext-console/api/v2/external/rebind", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+f.adminKey)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)

		if configGets.Load() < 2 {
			t.Fatalf("expected pre-commit + post-commit config probes, got %d", configGets.Load())
		}
		if oldRunActiveBeforeReconcileProbe.Load() {
			t.Fatalf("old-credential run %d was still active before post-commit reconcile probe", oldRunID)
		}
		if _, stillActive := f.manager.ActiveRunConfig(oldRunID); stillActive {
			t.Fatalf("old-credential run %d stayed active after rotation", oldRunID)
		}
		// Detached reconcile should complete with a new run using the rotated key despite client disconnect.
		newRunID := f.manager.StartCount()
		if newRunID <= oldRunID {
			t.Fatalf("expected detached reconcile to start a new run > %d, got %d", oldRunID, newRunID)
		}
		activeCfg, active := f.manager.ActiveRunConfig(newRunID)
		if !active || activeCfg.ManagementKey != newKey {
			t.Fatalf("detached reconcile did not replace collector with rotated key: active=%t", active)
		}
		// Wait for at least two new-key polls (> 500ms) while confirming zero 401 self-stops and no ongoing old-key polls.
		baseNewPolls := f.upstream.queueOKPolls.Load()
		waitForCondition(t, func() bool { return f.upstream.queueOKPolls.Load() >= baseNewPolls+1 })
		oldPollsAfterFirstNewTick := f.upstream.extraQueueKeyPolls.Load()
		waitForCondition(t, func() bool { return f.upstream.queueOKPolls.Load() >= baseNewPolls+2 })
		if got := f.upstream.extraQueueKeyPolls.Load(); got != oldPollsAfterFirstNewTick {
			t.Fatalf("old-credential run %d sent %d queue polls after replacement run %d started, want 0", oldRunID, got-oldPollsAfterFirstNewTick, newRunID)
		}
		if got := f.upstream.queueAuthPolls.Load(); got != 0 {
			t.Fatalf("unexpected %d auth-rejected queue polls across rotation", got)
		}
	})
}

func TestUpgradeExternalCollectorPatchErrorAndEdgeContracts(t *testing.T) {
	const configPath = "cpamp/usage-service/config"

	t.Run("WriteBlocked CPA rejects enabled pollIntervalMs and enabled=true with 409 while allowing disable", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 2500
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}
		f.worker.Start(t.Context())
		waitForCondition(t, func() bool { return f.manager.Status().Collector == "running" })

		f.upstream.mu.Lock()
		f.upstream.versionHeader = "v7.9.0"
		f.upstream.mu.Unlock()

		rec := f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000}}`, http.StatusConflict)
		if !strings.Contains(rec.Body.String(), "external_cpa_version_unsupported") {
			t.Fatalf("WriteBlocked poll PATCH = %s, want external_cpa_version_unsupported", rec.Body.String())
		}
		if f.saved(t).Collector.PollIntervalMS != 2500 {
			t.Fatalf("WriteBlocked PATCH mutated SQLite: poll=%d", f.saved(t).Collector.PollIntervalMS)
		}

		// Disabling collector still succeeds locally without probing CPA.
		f.request(t, http.MethodPatch, configPath, `{"enabled":false}`, http.StatusOK)
		if collectorsvc.ManagerCollectorEnabled(f.saved(t)) {
			t.Fatal("expected enabled=false to persist under WriteBlocked CPA")
		}

		// Re-enabling under WriteBlocked fails with 409 before persisting.
		recEnable := f.request(t, http.MethodPatch, configPath, `{"enabled":true}`, http.StatusConflict)
		if !strings.Contains(recEnable.Body.String(), "external_cpa_version_unsupported") {
			t.Fatalf("WriteBlocked enable PATCH = %s, want external_cpa_version_unsupported", recEnable.Body.String())
		}
		if collectorsvc.ManagerCollectorEnabled(f.saved(t)) {
			t.Fatal("WriteBlocked enable PATCH persisted enabled=true")
		}
	})

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprintf("first-time_%d_rejection_during_PATCH_probe_latches_refusal_and_saves_locally", status), func(t *testing.T) {
			f := newExternalCollectorFixture(t, false, 15*time.Second, true)
			initial := f.saved(t)
			initial.Collector.PollIntervalMS = 5000
			if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
				t.Fatal(err)
			}
			f.worker.Start(t.Context())
			waitForCondition(t, func() bool { return f.manager.Status().Collector == "running" })
			waitForCondition(t, func() bool { return f.upstream.queueOKPolls.Load() >= 1 })

			f.upstream.mu.Lock()
			f.upstream.rejectAuth = true
			f.upstream.rejectStatus = status
			f.upstream.mu.Unlock()

			beforePatch := f.upstream.mgmtRequests.Load()
			f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":33}}`, http.StatusOK)
			if got := f.upstream.mgmtRequests.Load(); got <= beforePatch {
				t.Fatalf("expected PATCH probe to contact CPA before latching %d refusal: before=%d after=%d", status, beforePatch, got)
			}
			saved := f.saved(t).Collector
			if saved.PollIntervalMS != 15000 || saved.BatchSize != 33 {
				t.Fatalf("local save under %d failed: poll=%d batch=%d", status, saved.PollIntervalMS, saved.BatchSize)
			}
			if _, active := f.manager.ActiveRuntimeConfig(); active {
				t.Fatalf("collector remained active after %d rejection during PATCH probe", status)
			}

			// Subsequent read must honor the latched refusal with zero upstream CPA calls.
			before := f.upstream.mgmtRequests.Load()
			f.request(t, http.MethodGet, "external/usage", "", http.StatusConflict)
			if got := f.upstream.mgmtRequests.Load(); got != before {
				t.Fatalf("latched refusal after %d leaked %d CPA calls", status, got-before)
			}
		})
	}

	t.Run("CPA 500 during PATCH probe returns 502 without persisting", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, true)
		initial := f.saved(t)
		initial.Collector.PollIntervalMS = 2500
		if err := f.store.SaveManagerConfig(t.Context(), initial); err != nil {
			t.Fatal(err)
		}
		f.upstream.mu.Lock()
		f.upstream.failConfig = true
		f.upstream.mu.Unlock()

		rec := f.request(t, http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":5000}}`, http.StatusBadGateway)
		if !strings.Contains(rec.Body.String(), "management_api_config_failed") {
			t.Fatalf("CPA 500 PATCH = %s, want management_api_config_failed", rec.Body.String())
		}
		if f.saved(t).Collector.PollIntervalMS != 2500 {
			t.Fatalf("CPA 500 PATCH mutated SQLite: poll=%d", f.saved(t).Collector.PollIntervalMS)
		}
	})

	t.Run("combined enabled and collector PATCH is rejected 400 before probing CPA", func(t *testing.T) {
		f := newExternalCollectorFixture(t, false, 15*time.Second, false)
		before := f.upstream.mgmtRequests.Load()
		f.request(t, http.MethodPatch, configPath, `{"enabled":true,"collector":{"pollIntervalMs":15000}}`, http.StatusBadRequest)
		if got := f.upstream.mgmtRequests.Load(); got != before {
			t.Fatalf("combined PATCH probed CPA %d times, want 0", got-before)
		}
		if collectorsvc.ManagerCollectorEnabled(f.saved(t)) || f.saved(t).Collector.PollIntervalMS == 15000 {
			t.Fatal("combined PATCH mutated SQLite")
		}
	})
}
