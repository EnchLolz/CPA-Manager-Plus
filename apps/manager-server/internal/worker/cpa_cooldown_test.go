package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

// fakeCodexCPA keeps cooldowns until they are reset, like CPA.
type fakeCodexCPA struct {
	until    map[string]time.Time
	usage    string
	reads    int
	resets   []string
	released []string
}

func (f *fakeCodexCPA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /v8/management/credentials":
		files := []map[string]any{}
		for i, tier := range []string{"promax", "plus"} {
			cooldowns := []map[string]any{}
			if until, ok := f.until[tier]; ok {
				cooldowns = append(cooldowns, map[string]any{"scope": "credential", "reason": "credential_quota", "retry_at": until.Format(time.RFC3339Nano)})
			}
			files = append(files, map[string]any{"name": "codex-" + tier + ".json", "provider": "codex", "auth_index": tier, "plan_type": tier, "priority": (i + 1) * 10, "cooldowns": cooldowns})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
	case "POST /v8/management/requests/api-call":
		f.reads++
		_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": f.usage})
	case "POST /v8/management/routing/cooldown/reset":
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.resets = append(f.resets, req["auth_index"])
		delete(f.until, req["auth_index"])
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	case "DELETE /v8/management/routing/session-affinity":
		f.released = append(f.released, r.URL.Query().Get("auth_index"))
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

const (
	codexUsageLeft  = `{"rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":0},"secondary_window":{"used_percent":0}}}`
	codexUsageSpent = `{"rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":3},"secondary_window":{"used_percent":100}}}`
)

// Replays Kiwi on 2027-01-01: Plus hit its weekly limit, CPA benched it for 97
// hours, OpenAI reset the limit early, and ProMax kept taking every request.
func TestCodexReturnsToPlusWhenItsLimitIsResetEarly(t *testing.T) {
	t.Setenv("USAGE_DATA_DIR", t.TempDir())
	t.Setenv("CODEX_TIER_PRIORITY", "true")
	t.Setenv("CODEX_TIER_ORDER", "")
	cpa := &fakeCodexCPA{until: map[string]time.Time{"plus": time.Now().Add(97 * time.Hour)}, usage: codexUsageSpent}
	server := httptest.NewServer(cpa)
	defer server.Close()
	w := NewCodexTierPriorityWorker(quotaTestConfig{store.Setup{CPAUpstreamURL: server.URL, ManagementKey: "test"}})
	poll := func() {
		t.Helper()
		if err := w.poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	if cpa.reads != 1 || len(cpa.resets) != 0 || len(cpa.released) != 0 {
		t.Fatalf("a spent account was touched: %+v", cpa)
	}
	cpa.usage = codexUsageLeft
	poll()
	if !slices.Equal(cpa.resets, []string{"plus"}) || !slices.Equal(cpa.released, []string{"promax"}) {
		t.Fatalf("Plus was not put back: resets %v released %v", cpa.resets, cpa.released)
	}
	poll()
	if len(cpa.resets) != 1 || len(cpa.released) != 1 || cpa.reads != 2 {
		t.Fatalf("recovery repeated: %+v", cpa)
	}
	// Rejected again at once: trust the limiter instead of retrying every poll.
	cpa.until["plus"] = time.Now().Add(97 * time.Hour)
	poll()
	if len(cpa.resets) != 1 {
		t.Fatalf("cooldown cleared again after %v", staleCooldownRetryAfter)
	}
	// A cooldown that ends by itself also brings sessions back.
	delete(cpa.until, "plus")
	poll()
	if !slices.Equal(cpa.released, []string{"promax", "promax"}) {
		t.Fatalf("sessions stayed on ProMax: %v", cpa.released)
	}
}

func TestParseCodexHasQuota(t *testing.T) {
	for body, want := range map[string]bool{
		codexUsageLeft:  true,
		codexUsageSpent: false,
		`{"rate_limit":{"allowed":true,"primary_window":{"used_percent":100}}}`: false,
		`{"rate_limit":{"allowed":true}}`:                                       false,
	} {
		if got, err := parseCodexHasQuota(json.RawMessage(body)); err != nil || got != want {
			t.Errorf("%s: got %v %v", body, got, err)
		}
	}
	for _, body := range []string{`{}`, `null`, `{"rate_limit":null}`, `oops`} {
		if got, err := parseCodexHasQuota(json.RawMessage(body)); err == nil || got {
			t.Errorf("%s accepted", body)
		}
	}
}
