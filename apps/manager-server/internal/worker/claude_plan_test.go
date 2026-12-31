package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestParseClaudePlan(t *testing.T) {
	for raw, want := range map[string]string{
		`{"organization":{"organization_type":"claude_max"},"account":{"has_claude_max":true,"has_claude_pro":false}}`: "plan_max",
		// The same person's Team login still carries the personal Max flag.
		`{"organization":{"organization_type":"claude_team","subscription_status":"active"},"account":{"has_claude_max":true}}`:   "plan_team",
		`{"organization":{"organization_type":"claude_team","subscription_status":"canceled"},"account":{"has_claude_pro":true}}`: "plan_pro",
		`{"account":{"has_claude_max":false,"has_claude_pro":false}}`:                                                             "plan_free",
		`{"account":{}}`: "",
		`not json`:       "",
	} {
		if got := parseClaudePlan(json.RawMessage(raw)); got != want {
			t.Errorf("%s = %q, want %q", raw, got, want)
		}
	}
}

func TestClaudePlansAreLookedUpOnceADayAndSurviveARestart(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	calls, fail := map[string]int{}, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ AuthIndex, URL string }
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.URL != claudeProfileURL {
			t.Errorf("unexpected request %s", request.URL)
		}
		calls[request.AuthIndex]++
		if fail {
			_, _ = w.Write([]byte(`{"status_code":429,"body":"{}"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status_code":200,"body":"{\"account\":{\"has_claude_max\":true}}"}`))
	}))
	defer server.Close()
	previous := CurrentRoutingStatus()["claude"]
	defer updateRoutingStatus("claude", func(s *RoutingStatus) { *s = previous })
	updateRoutingStatus("claude", func(s *RoutingStatus) { *s = RoutingStatus{Order: []RoutingAccount{{AuthIndex: "a"}}} })

	dir := t.TempDir()
	newWorker := func() *ClaudeQuotaWorker {
		w := &ClaudeQuotaWorker{client: server.Client(), now: func() time.Time { return now }, retries: map[string]claudeQuotaRetry{"expired": {Error: "provider HTTP 401"}}}
		w.loadPlans(dir)
		return w
	}
	setup := store.Setup{CPAUpstreamURL: server.URL}
	files := []cpaauthfiles.File{
		{Provider: "claude", AuthIndex: "a"},
		{Provider: "claude", AuthIndex: "off", Disabled: true},
		{Provider: "claude", AuthIndex: "expired"},
		{Provider: "codex", AuthIndex: "other"},
	}
	w := newWorker()
	w.refreshPlans(context.Background(), setup, files)
	w.refreshPlans(context.Background(), setup, files)
	if len(calls) != 1 || calls["a"] != 1 || CurrentRoutingStatus()["claude"].Order[0].Plan != "plan_max" {
		t.Fatalf("calls = %v, order = %+v", calls, CurrentRoutingStatus()["claude"].Order)
	}

	w = newWorker()
	w.refreshPlans(context.Background(), setup, files)
	if calls["a"] != 1 || w.plans["a"].Plan != "plan_max" {
		t.Fatalf("after a restart: calls = %v, plans = %+v", calls, w.plans)
	}

	// A failed lookup keeps the known plan and waits before trying again.
	fail, now = true, now.Add(25*time.Hour)
	w.refreshPlans(context.Background(), setup, files)
	w.refreshPlans(context.Background(), setup, files)
	if calls["a"] != 2 || w.plans["a"].Plan != "plan_max" || len(w.retries) != 1 {
		t.Fatalf("after a failure: calls = %v, plans = %+v, retries = %+v", calls, w.plans, w.retries)
	}

	w.refreshPlans(context.Background(), setup, nil)
	if len(w.plans) != 0 {
		t.Fatalf("removed account kept its plan: %+v", w.plans)
	}
}
