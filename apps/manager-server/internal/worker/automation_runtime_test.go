package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	collectorpkg "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	automationsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/automation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestAutomationUsageHandlerGatesNewEvents(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	settings := automationsvc.New(config.Config{}, st)
	quota := &recordingQuotaAutomationWorker{}
	account := &recordingAccountAutomationWorker{}
	handler := NewAutomationRuntime(settings, quota, account).handler

	handler.HandleUsageEvents(ctx, collectorpkg.RuntimeConfig{}, []usage.Event{{EventHash: "evt-off"}})
	if quota.handleCount != 0 || account.handleCount != 0 {
		t.Fatalf("disabled handlers were called quota=%d account=%d", quota.handleCount, account.handleCount)
	}

	if _, err := settings.Update(ctx, automationsvc.UpdateRequest{QuotaCooldownEnabled: boolPtr(true)}); err != nil {
		t.Fatalf("enable quota: %v", err)
	}
	handler.HandleUsageEvents(ctx, collectorpkg.RuntimeConfig{}, []usage.Event{{EventHash: "evt-quota"}})
	if quota.handleCount != 1 || account.handleCount != 0 {
		t.Fatalf("quota-only counts quota=%d account=%d", quota.handleCount, account.handleCount)
	}

	if _, err := settings.Update(ctx, automationsvc.UpdateRequest{AccountActionsEnabled: boolPtr(true), AccountActionsAutoDisable: boolPtr(true)}); err != nil {
		t.Fatalf("enable account actions: %v", err)
	}
	handler.HandleUsageEvents(ctx, collectorpkg.RuntimeConfig{}, []usage.Event{{EventHash: "evt-both"}})
	if quota.handleCount != 2 || account.handleCount != 1 || !account.autoDisable {
		t.Fatalf("enabled counts quota=%d account=%d auto=%t", quota.handleCount, account.handleCount, account.autoDisable)
	}
}

func TestAutomationRuntimeReloadUpdatesAutoDisable(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	settings := automationsvc.New(config.Config{}, st)
	account := &recordingAccountAutomationWorker{}
	runtime := NewAutomationRuntime(settings, &recordingQuotaAutomationWorker{}, account)

	if _, err := settings.Update(ctx, automationsvc.UpdateRequest{AccountActionsEnabled: boolPtr(true), AccountActionsAutoDisable: boolPtr(true)}); err != nil {
		t.Fatalf("enable auto-disable: %v", err)
	}
	if err := runtime.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !account.autoDisable {
		t.Fatalf("autoDisable not enabled after reload")
	}
}

func TestAutomationRuntimeStartPreservesCollectorUsageEventFanout(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	settings := automationsvc.New(config.Config{}, st)
	if _, err := settings.Update(ctx, automationsvc.UpdateRequest{
		QuotaCooldownEnabled:      boolPtr(true),
		AccountActionsEnabled:     boolPtr(true),
		AccountActionsAutoDisable: boolPtr(true),
	}); err != nil {
		t.Fatalf("enable automation: %v", err)
	}
	quota := &recordingQuotaAutomationWorker{}
	account := &recordingAccountAutomationWorker{}
	runtime := NewAutomationRuntime(settings, quota, account)

	var projectionEvents int
	fanout := NewUsageEventFanout(
		runtime.UsageEventHandler(),
		collectorpkg.UsageEventHandlerFunc(func(_ context.Context, _ collectorpkg.RuntimeConfig, events []usage.Event) {
			projectionEvents += len(events)
		}),
	)
	manager := collectorpkg.NewManager(config.Config{}, st)
	manager.SetUsageEventHandler(fanout)

	runtime.Start(ctx)
	if quota.startCount != 1 || account.startCount != 1 {
		t.Fatalf("worker start counts quota=%d account=%d, want 1/1", quota.startCount, account.startCount)
	}
	fanout.HandleUsageEvents(ctx, collectorpkg.RuntimeConfig{}, []usage.Event{{EventHash: "evt-fanout"}})
	if quota.handleCount != 1 || account.handleCount != 1 || projectionEvents != 1 {
		t.Fatalf("fanout counts quota=%d account=%d projection=%d, want 1/1/1", quota.handleCount, account.handleCount, projectionEvents)
	}
}

func TestAutomationUsageHandlerForwardsRuntimeConfigToAccountWorker(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	settings := automationsvc.New(config.Config{}, st)
	quota := &recordingQuotaAutomationWorker{}
	account := &recordingAccountAutomationWorker{}
	h := NewAutomationRuntime(settings, quota, account).handler

	oldCfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: "http://old-cpa", ManagementKey: "old-mgmt"}
	newCfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: "http://new-cpa", ManagementKey: "new-mgmt"}
	h.UpdateRuntimeConfig(ctx, oldCfg)
	if quota.runtimeCount != 1 || account.runtimeCount != 1 {
		t.Fatalf("update counts quota=%d account=%d, want 1/1", quota.runtimeCount, account.runtimeCount)
	}
	if account.lastRuntime != oldCfg {
		t.Fatalf("account runtime = %#v, want %#v", account.lastRuntime, oldCfg)
	}
	h.RejectRuntimeConfig(oldCfg)
	if account.rejectCount != 1 || account.lastRejected != oldCfg {
		t.Fatalf("account reject count=%d cfg=%#v, want 1/%#v", account.rejectCount, account.lastRejected, oldCfg)
	}
	h.UpdateRuntimeConfig(ctx, newCfg)
	if account.runtimeCount != 2 || account.lastRuntime != newCfg {
		t.Fatalf("account runtime = %#v, want %#v", account.lastRuntime, newCfg)
	}
}

func TestAutomationRuntimeUsageEventHandlerBlocksRejectedAccountActionCredential(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	settings := automationsvc.New(config.Config{}, st)
	if _, err := settings.Update(ctx, automationsvc.UpdateRequest{
		AccountActionsEnabled:     boolPtr(true),
		AccountActionsAutoDisable: boolPtr(true),
	}); err != nil {
		t.Fatalf("enable account actions: %v", err)
	}
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Header.Get("Authorization")+" "+r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":         "runtime-codex-7",
			"name":       "codex-auth.json",
			"auth_index": "7",
			"provider":   "codex",
			"account":    "user@example.com",
			"account_id": "acct-123",
			"disabled":   false,
		}})
	}))
	defer server.Close()

	oldCfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: server.URL, ManagementKey: "rejected-mgmt"}
	runtime := NewAutomationRuntime(settings, &recordingQuotaAutomationWorker{}, NewAccountActionCandidateWorker(st, true))
	handler := runtime.UsageEventHandler()
	if _, ok := handler.(collectorpkg.UsageRuntimeConfigHandler); !ok {
		t.Fatalf("handler %T does not implement UsageRuntimeConfigHandler", handler)
	}
	if _, ok := handler.(collectorpkg.UsageRuntimeConfigRejecter); !ok {
		t.Fatalf("handler %T does not implement UsageRuntimeConfigRejecter", handler)
	}
	handler.(collectorpkg.UsageRuntimeConfigHandler).UpdateRuntimeConfig(ctx, oldCfg)
	handler.(collectorpkg.UsageRuntimeConfigRejecter).RejectRuntimeConfig(oldCfg)

	handler.HandleUsageEvents(ctx, oldCfg, []usage.Event{{
		Failed:           true,
		FailStatusCode:   401,
		EventHash:        "evt-rejected-cred",
		Provider:         "codex",
		AuthFileSnapshot: "codex-auth.json",
		AuthIndex:        "7",
		AccountSnapshot:  "user@example.com",
		FailSummary:      "invalidated OAuth token",
	}})
	worker := runtime.accountWorker.(*AccountActionCandidateWorker)
	candidate := <-worker.jobs
	worker.handleCandidate(ctx, candidate)

	if len(requests) != 0 {
		t.Fatalf("CPA requests after rejected credential = %v, want none", requests)
	}
	items, err := st.ListAccountActionCandidates(ctx, model.AccountActionStatusPending, 10)
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if len(items) != 1 || !strings.Contains(items[0].LastError, "superseded or rejected") {
		t.Fatalf("items = %#v", items)
	}
}

func TestAutomationRuntimeUsageEventHandlerDropsStaleAccountCandidateAfterRebind(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	settings := automationsvc.New(config.Config{}, st)
	if _, err := settings.Update(ctx, automationsvc.UpdateRequest{
		AccountActionsEnabled:     boolPtr(true),
		AccountActionsAutoDisable: boolPtr(true),
	}); err != nil {
		t.Fatalf("enable account actions: %v", err)
	}
	var oldRequests, newRequests int
	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldRequests++
		http.Error(w, "old source should not be called", http.StatusInternalServerError)
	}))
	defer oldServer.Close()
	newServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newRequests++
		http.Error(w, "new source should not receive stale candidate", http.StatusInternalServerError)
	}))
	defer newServer.Close()

	oldCfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: oldServer.URL, ManagementKey: "old-mgmt"}
	newCfg := collectorpkg.RuntimeConfig{CPAUpstreamURL: newServer.URL, ManagementKey: "new-mgmt"}
	runtime := NewAutomationRuntime(settings, &recordingQuotaAutomationWorker{}, NewAccountActionCandidateWorker(st, true))
	handler := runtime.handler
	handler.UpdateRuntimeConfig(ctx, oldCfg)
	handler.HandleUsageEvents(ctx, oldCfg, []usage.Event{{
		Failed:           true,
		FailStatusCode:   401,
		EventHash:        "evt-old-cred",
		Provider:         "codex",
		AuthFileSnapshot: "codex-auth.json",
		AuthIndex:        "7",
		AccountSnapshot:  "user@example.com",
		FailSummary:      "invalidated OAuth token",
	}})
	worker := runtime.accountWorker.(*AccountActionCandidateWorker)
	candidate := <-worker.jobs

	handler.UpdateRuntimeConfig(ctx, newCfg)
	worker.handleCandidate(ctx, candidate)

	if oldRequests != 0 || newRequests != 0 {
		t.Fatalf("CPA requests old=%d new=%d, want 0/0", oldRequests, newRequests)
	}
}

func TestCancelledUpdateRuntimeConfigCannotOverwriteNewerBindingInEitherWorker(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Seed a due quota cooldown so quotaWorker.UpdateRuntimeConfig(runCtx1, cfg1) blocks on enableDue HTTP I/O.
	now := time.Now()
	if _, err := st.UpsertQuotaCooldown(context.Background(), store.QuotaCooldownUpsert{
		AuthFileName:    "codex-auth.json",
		AuthIndex:       "7",
		AccountSnapshot: "user@example.com",
		Provider:        "codex",
		Owner:           model.QuotaCooldownOwnerUsage429,
		ReasonCode:      quotaReasonCodexUsageLimit,
		WindowKind:      "five_hour",
		DisabledAtMS:    now.Add(-2 * time.Minute).UnixMilli(),
		RecoverAtMS:     now.Add(-1 * time.Minute).UnixMilli(),
		EventHash:       "evt-due-concurrency",
	}); err != nil {
		t.Fatalf("seed due cooldown: %v", err)
	}

	enteredEnableDue := make(chan struct{})
	releaseEnableDue := make(chan struct{})
	var once sync.Once
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(enteredEnableDue) })
		select {
		case <-releaseEnableDue:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server1.Close()

	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{})
	}))
	defer server2.Close()

	settings := automationsvc.New(config.Config{}, st)
	quotaWorker := NewRateLimitAutoDisableWorker(st)
	accountWorker := NewAccountActionCandidateWorker(st, true)
	handler := NewAutomationRuntime(settings, quotaWorker, accountWorker).handler

	cfg1 := collectorpkg.RuntimeConfig{CPAUpstreamURL: server1.URL, ManagementKey: "key-1"}
	cfg2 := collectorpkg.RuntimeConfig{CPAUpstreamURL: server2.URL, ManagementKey: "key-2"}

	runCtx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	update1Done := make(chan struct{})
	go func() {
		defer close(update1Done)
		handler.UpdateRuntimeConfig(runCtx1, cfg1)
	}()

	select {
	case <-enteredEnableDue:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for run 1 quotaWorker.enableDue I/O")
	}

	// While run 1 is blocked inside quotaWorker.enableDue, supersede it with run 2.
	cancel1()
	runCtx2 := context.Background()
	handler.UpdateRuntimeConfig(runCtx2, cfg2)

	// Even if a late goroutine invokes UpdateRuntimeConfig with cancelled runCtx1 directly on both workers,
	// neither worker may overwrite cfg2.
	handler.UpdateRuntimeConfig(runCtx1, cfg1)
	accountWorker.UpdateRuntimeConfig(runCtx1, cfg1)
	quotaWorker.UpdateRuntimeConfig(runCtx1, cfg1)
	close(releaseEnableDue)
	<-update1Done

	accountWorker.mu.RLock()
	accURL, accKey := accountWorker.baseURL, accountWorker.managementKey
	accountWorker.mu.RUnlock()
	if accURL != cfg2.CPAUpstreamURL || accKey != cfg2.ManagementKey {
		t.Fatalf("accountWorker binding = (%q, %q), want cfg2 (%q, %q)", accURL, accKey, cfg2.CPAUpstreamURL, cfg2.ManagementKey)
	}

	quotaURL, quotaKey := quotaWorker.runtimeConfig()
	if quotaURL != cfg2.CPAUpstreamURL || quotaKey != cfg2.ManagementKey {
		t.Fatalf("quotaWorker binding = (%q, %q), want cfg2 (%q, %q)", quotaURL, quotaKey, cfg2.CPAUpstreamURL, cfg2.ManagementKey)
	}
}

func TestAutomationUsageHandlerUpdatesAccountWorkerBeforeQuotaWorkerIO(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/usage.sqlite")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var order []string
	quota := &orderedQuotaWorker{onUpdate: func() { order = append(order, "quota") }}
	account := &orderedAccountWorker{onUpdate: func() { order = append(order, "account") }}
	h := NewAutomationRuntime(automationsvc.New(config.Config{}, st), quota, account).handler

	h.UpdateRuntimeConfig(context.Background(), collectorpkg.RuntimeConfig{
		CPAUpstreamURL: "http://cpa.test",
		ManagementKey:  "mgmt",
	})
	if len(order) != 2 || order[0] != "account" || order[1] != "quota" {
		t.Fatalf("UpdateRuntimeConfig call order = %v, want [account quota]", order)
	}
}

type orderedQuotaWorker struct {
	recordingQuotaAutomationWorker
	onUpdate func()
}

func (w *orderedQuotaWorker) UpdateRuntimeConfig(ctx context.Context, cfg collectorpkg.RuntimeConfig) {
	if w.onUpdate != nil {
		w.onUpdate()
	}
	w.recordingQuotaAutomationWorker.UpdateRuntimeConfig(ctx, cfg)
}

type orderedAccountWorker struct {
	recordingAccountAutomationWorker
	onUpdate func()
}

func (w *orderedAccountWorker) UpdateRuntimeConfig(ctx context.Context, cfg collectorpkg.RuntimeConfig) {
	if w.onUpdate != nil {
		w.onUpdate()
	}
	w.recordingAccountAutomationWorker.UpdateRuntimeConfig(ctx, cfg)
}

type recordingQuotaAutomationWorker struct {
	startCount   int
	handleCount  int
	runtimeCount int
}

func (w *recordingQuotaAutomationWorker) Start(context.Context) {
	w.startCount++
}

func (w *recordingQuotaAutomationWorker) HandleUsageEvents(context.Context, collectorpkg.RuntimeConfig, []usage.Event) {
	w.handleCount++
}

func (w *recordingQuotaAutomationWorker) UpdateRuntimeConfig(context.Context, collectorpkg.RuntimeConfig) {
	w.runtimeCount++
}

type recordingAccountAutomationWorker struct {
	startCount   int
	handleCount  int
	runtimeCount int
	rejectCount  int
	autoDisable  bool
	lastRuntime  collectorpkg.RuntimeConfig
	lastRejected collectorpkg.RuntimeConfig
}

func (w *recordingAccountAutomationWorker) Start(context.Context) {
	w.startCount++
}

func (w *recordingAccountAutomationWorker) SetAutoDisable(enabled bool) {
	w.autoDisable = enabled
}

func (w *recordingAccountAutomationWorker) HandleUsageEvents(context.Context, collectorpkg.RuntimeConfig, []usage.Event) {
	w.handleCount++
}

func (w *recordingAccountAutomationWorker) UpdateRuntimeConfig(_ context.Context, cfg collectorpkg.RuntimeConfig) {
	w.runtimeCount++
	w.lastRuntime = cfg
}

func (w *recordingAccountAutomationWorker) RejectRuntimeConfig(cfg collectorpkg.RuntimeConfig) {
	w.rejectCount++
	w.lastRejected = cfg
}

func boolPtr(value bool) *bool {
	return &value
}
