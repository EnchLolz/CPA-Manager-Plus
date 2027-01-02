package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	quotasvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestResetPriorityPinGoesFirstUnlessExhausted(t *testing.T) {
	const now int64 = 10000000
	a, b, c := now+100000, now+200000, now+300000
	usedA, usedB, usedC := 77.0, 0.0, 0.0
	files := []cpaauthfiles.File{{Name: "max-7h", AuthIndex: "a", Provider: "claude"}, {Name: "max-9h", AuthIndex: "b", Provider: "claude"}, {Name: "team", AuthIndex: "c", Provider: "claude"}}
	windows := map[string]quotasvc.WindowInput{
		"a": {CycleEndMS: &a, ObservedAtMS: now, UsedPercent: &usedA},
		"b": {CycleEndMS: &b, ObservedAtMS: now, UsedPercent: &usedB},
		"c": {CycleEndMS: &c, ObservedAtMS: now, UsedPercent: &usedC},
	}
	check := func(pinned string, a, b, c int) {
		t.Helper()
		plan, err := planResetPriorities(files, windows, nil, now, pinned)
		if err != nil || len(plan) != 3 {
			t.Fatalf("plan=%v err=%v", plan, err)
		}
		want := map[string]int{"a": a, "b": b, "c": c}
		for _, item := range plan {
			if item.priority != want[item.file.AuthIndex] {
				t.Fatalf("pin %q: %s has priority %d, want %d", pinned, item.file.AuthIndex, item.priority, want[item.file.AuthIndex])
			}
		}
		if pinned != "" && want[pinned] == 20 && usedB < 100 && plan[0].file.AuthIndex != pinned {
			t.Fatalf("pin %q is not listed first", pinned)
		}
	}
	check("", 10, 10, 10)
	check("b", 10, 20, 10)
	check("c", 10, 10, 20)
	check("missing", 10, 10, 10)
	// An exhausted pinned account cannot serve traffic, so it keeps its automatic slot.
	usedB = 100
	check("b", 20, 10, 20)
}

func TestCodexPinGoesAheadOfTierOrder(t *testing.T) {
	files := []cpaauthfiles.File{
		{Name: "codex-a-plus.json", Provider: "codex", AuthIndex: "plus", Raw: map[string]any{}},
		{Name: "codex-b-promax.json", Provider: "codex", AuthIndex: "promax", Raw: map[string]any{}},
		{Name: "codex-c-pro.json", Provider: "codex", AuthIndex: "pro", Raw: map[string]any{}},
	}
	plan := planCodexTierPriorities(files, parseCodexTierOrder(""), "promax")
	if plan[0].file.AuthIndex != "promax" || plan[0].priority != 30 || plan[1].tier != "plus" || plan[2].tier != "pro" {
		t.Fatalf("unexpected pinned codex plan %+v", plan)
	}
}

// fakeClaudeCPA serves the three CPA management routes the Claude worker uses
// and records priority writes like CPA does, as JSON numbers in the file list.
type fakeClaudeCPA struct {
	mu         sync.Mutex
	resets     map[string]time.Time
	used       map[string]float64
	denied     map[string]bool
	disabled   map[string]bool
	priorities map[string]int
	weights    map[string]int
	patches    int
}

func (f *fakeClaudeCPA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/v8/management/credentials":
		files := []map[string]any{}
		for _, index := range []string{"a", "b"} {
			file := map[string]any{"name": index + ".json", "provider": "claude", "auth_index": index, "disabled": f.disabled[index], "priority": f.priorities[index]}
			if weight, ok := f.weights[index]; ok {
				file["weight"] = weight
			}
			files = append(files, file)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
	case "/v8/management/requests/api-call":
		var req struct {
			AuthIndex string `json:"authIndex"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if f.denied[req.AuthIndex] {
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 403, "body": "denied"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": map[string]any{"seven_day": map[string]any{"utilization": f.used[req.AuthIndex], "resets_at": f.resets[req.AuthIndex].Format(time.RFC3339)}}})
	case "/v8/management/credentials/fields":
		var req struct {
			Name     string `json:"name"`
			Priority *int   `json:"priority"`
			Weight   *int   `json:"weight"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		index := req.Name[:len(req.Name)-len(".json")]
		if req.Priority != nil {
			f.priorities[index] = *req.Priority
		}
		if req.Weight != nil {
			if f.weights == nil {
				f.weights = map[string]int{}
			}
			f.weights[index] = *req.Weight
		}
		f.patches++
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeClaudeCPA) snapshot() (map[string]int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int{}
	for k, v := range f.priorities {
		out[k] = v
	}
	return out, f.patches
}

func TestClaudePinAppliesImmediatelyPersistsAndEnds(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("USAGE_DATA_DIR", dataDir)
	t.Setenv("CLAUDE_RESET_PRIORITY", "true")
	now := time.Now().UTC().Truncate(time.Second)
	cpa := &fakeClaudeCPA{
		resets:     map[string]time.Time{"a": now.Add(7 * time.Hour), "b": now.Add(9 * time.Hour)},
		used:       map[string]float64{"a": 77, "b": 0},
		denied:     map[string]bool{},
		disabled:   map[string]bool{},
		priorities: map[string]int{},
	}
	server := httptest.NewServer(cpa)
	defer server.Close()
	config := quotaTestConfig{store.Setup{CPAUpstreamURL: server.URL, ManagementKey: "test"}}
	newWorker := func() *ClaudeQuotaWorker {
		w := NewClaudeQuotaWorker(config, &quotaTestWriter{})
		w.now = func() time.Time { return now }
		return w
	}
	worker := newWorker()
	if err := worker.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := cpa.snapshot(); got["a"] != 10 || got["b"] != 10 {
		t.Fatalf("accounts do not share the top priority: %v", got)
	}
	if cpa.weights["a"] < 1 || cpa.weights["b"] <= cpa.weights["a"] {
		t.Fatalf("weights do not follow quota left: %v", cpa.weights)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker.pins = registerRoutingPinner("claude")
	go serveRoutingPins(ctx, nil, worker.pins, worker.setPin)
	if err := PinRouting(ctx, "claude", "b", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := cpa.snapshot(); got["b"] != 20 || got["a"] != 10 {
		t.Fatalf("pin not applied: %v", got)
	}
	status := CurrentRoutingStatus()["claude"]
	if status.Pin == nil || status.Pin.UntilMS != cpa.resets["b"].UnixMilli() || !status.Order[0].Pinned || status.Order[0].AuthIndex != "b" || status.Order[1].Pinned {
		t.Fatalf("pin status: %+v", status)
	}
	if err := PinRouting(ctx, "claude", "missing", false); !errors.Is(err, ErrRoutingPinTarget) {
		t.Fatalf("unknown credential accepted: %v", err)
	}
	if err := PinRouting(ctx, "gemini", "b", false); !errors.Is(err, ErrRoutingUnavailable) {
		t.Fatalf("provider without a worker accepted: %v", err)
	}

	// A restart keeps the pin, and unchanged priorities are not rewritten.
	restarted := newWorker()
	if restarted.pin == nil || restarted.pin.AuthIndex != "b" {
		t.Fatalf("pin not restored: %+v", restarted.pin)
	}
	_, before := cpa.snapshot()
	if err := restarted.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, after := cpa.snapshot(); after != before || got["b"] != 20 {
		t.Fatalf("restart rewrote priorities: %v patches %d -> %d", got, before, after)
	}

	// A quota read that starts failing keeps the last observation, the pin, and
	// the order, reports the failure, and defers the next read.
	cpa.mu.Lock()
	cpa.denied["b"] = true
	cpa.priorities["a"], cpa.priorities["b"] = 20, 10
	cpa.mu.Unlock()
	if err := restarted.poll(context.Background()); err != nil {
		t.Fatalf("one unreadable quota stopped routing: %v", err)
	}
	if got, _ := cpa.snapshot(); got["b"] != 20 || got["a"] != 10 {
		t.Fatalf("pin dropped while a quota was unreadable: %v", got)
	}
	status = CurrentRoutingStatus()["claude"]
	if first := status.Order[0]; first.AuthIndex != "b" || first.QuotaUnknown || first.QuotaErrorStatus != 403 || first.QuotaError == "" || status.LastError != "" {
		t.Fatalf("failing quota status: %+v", status)
	}
	if !restarted.retries["b"].Until.After(now) {
		t.Fatalf("rejected credential not deferred: %+v", restarted.retries["b"])
	}
	cpa.mu.Lock()
	cpa.denied["b"] = false
	cpa.mu.Unlock()

	// The pin ends at the pinned account's weekly reset.
	restarted.pin.UntilMS = now.UnixMilli()
	if err := restarted.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := cpa.snapshot(); restarted.pin != nil || got["a"] != 10 || got["b"] != 10 {
		t.Fatalf("expired pin still applied: %+v %v", restarted.pin, got)
	}
	if _, err := os.Stat(routingPinPath(dataDir, "claude")); !os.IsNotExist(err) {
		t.Fatalf("expired pin still persisted: %v", err)
	}

	// Disabling the pinned credential clears the pin.
	if err := restarted.setPin(context.Background(), "b", false); err != nil {
		t.Fatal(err)
	}
	cpa.mu.Lock()
	cpa.disabled["b"] = true
	cpa.mu.Unlock()
	if err := restarted.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if restarted.pin != nil || CurrentRoutingStatus()["claude"].Pin != nil {
		t.Fatalf("pin on a disabled credential kept: %+v", restarted.pin)
	}
}

func TestPersistentClaudePinSurvivesQuotaReset(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("USAGE_DATA_DIR", dataDir)
	t.Setenv("CLAUDE_RESET_PRIORITY", "true")
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(9 * time.Hour)
	cpa := &fakeClaudeCPA{
		resets:     map[string]time.Time{"a": now.Add(7 * time.Hour), "b": reset},
		used:       map[string]float64{"a": 0, "b": 0},
		priorities: map[string]int{},
	}
	server := httptest.NewServer(cpa)
	defer server.Close()
	config := quotaTestConfig{store.Setup{CPAUpstreamURL: server.URL, ManagementKey: "test"}}
	newWorker := func() *ClaudeQuotaWorker {
		w := NewClaudeQuotaWorker(config, &quotaTestWriter{})
		w.now = func() time.Time { return now }
		return w
	}
	ctx := context.Background()
	worker := newWorker()
	if err := worker.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.setPin(ctx, "b", true); err != nil {
		t.Fatal(err)
	}
	if got, _ := cpa.snapshot(); got["b"] != 20 {
		t.Fatalf("persistent pin did not move b first: %v", got)
	}

	cpa.mu.Lock()
	cpa.used["b"] = 100
	cpa.mu.Unlock()
	if err := worker.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := cpa.snapshot(); got["a"] != 20 {
		t.Fatalf("exhausted b still ranked ahead of a: %v", got)
	}

	now = reset.Add(time.Minute)
	cpa.mu.Lock()
	cpa.used["b"] = 0
	cpa.resets["a"] = now.Add(2 * time.Hour)
	cpa.resets["b"] = now.Add(7 * 24 * time.Hour)
	cpa.mu.Unlock()
	restarted := newWorker()
	if err := restarted.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := cpa.snapshot(); got["b"] != 20 {
		t.Fatalf("b did not return to first after reset: %v", got)
	}
	if pin := loadRoutingPin(routingPinPath(dataDir, "claude")); pin == nil || !pin.Persistent || pin.UntilMS != 0 {
		t.Fatalf("persistent pin acquired an expiration: %+v", pin)
	}
}
