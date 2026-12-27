package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

type externalCollectorFixture struct {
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
	return &externalCollectorFixture{upstream, st, manager, w, owner, app.Handler(), adminKey}
}

func (f *externalCollectorFixture) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/ext-console/api/v2/"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.adminKey)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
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
		f.owner.collectorMutationMu.Lock()

		editDone := make(chan int, 1)
		go func() {
			editDone <- f.do(http.MethodPatch, configPath, `{"collector":{"pollIntervalMs":15000,"batchSize":42}}`).Code
		}()

		// Give the PATCH goroutine a moment to park on collectorMutationMu, then commit enabled=true.
		time.Sleep(30 * time.Millisecond)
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
