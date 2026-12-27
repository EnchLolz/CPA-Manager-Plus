package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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
	if err := attachCompletedUpgradeRouting(t.Context(), cfg, st, app, ws.gatewayAdmitted, upgradeCanonicalDependencies{
		Protector: protector, Workspace: ws, CollectorWorker: w,
	}); err != nil {
		t.Fatal(err)
	}
	return &externalCollectorFixture{upstream, st, manager, w, app.Handler(), adminKey}
}

func (f *externalCollectorFixture) request(t *testing.T, method, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/ext-console/api/v2/"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.adminKey)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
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
