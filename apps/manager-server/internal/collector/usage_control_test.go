package collector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const fullCPAv8129StateOnlyPayload = `{
	"timestamp":"2026-12-17T00:00:00Z",
	"latency_ms":15,
	"ttft_ms":0,
	"source":"oauth",
	"auth_index":"late-result",
	"access_token_sha256":"abc123",
	"client_ip":"",
	"resolved_client_ip":"",
	"x_forwarded_for":"",
	"user_agent":"",
	"tokens":{
		"input_tokens":0,
		"output_tokens":0,
		"reasoning_tokens":0,
		"cached_tokens":0,
		"cache_read_tokens":0,
		"cache_read_tokens_present":true,
		"cache_creation_tokens":0,
		"total_tokens":0
	},
	"failed":true,
	"generate":false,
	"stream":false,
	"fail":{
		"status_code":403,
		"body":"account suspended",
		"code":"tos_violation",
		"credential_scope":true,
		"state_only":true,
		"retry_after_ns":60000000000
	},
	"accounting_version":2,
	"token_breakdown":{
		"schema_version":2,
		"quality":"complete",
		"total_tokens":0,
		"input":{
			"total_tokens":0,
			"uncached_tokens":0,
			"cache_read_tokens":0,
			"cache_write_tokens":0
		},
		"output":{
			"total_tokens":0,
			"non_reasoning_tokens":0,
			"reasoning_tokens":0
		},
		"unclassified_tokens":0
	},
	"provider":"antigravity",
	"auth_id":"auth-1",
	"executor_type":"home-result",
	"model":"claude-sonnet-4-6",
	"alias":"claude-sonnet-4-6",
	"endpoint":"",
	"auth_type":"antigravity",
	"api_key":"",
	"is_native_key":false,
	"request_id":"",
	"execution_id":"exec-state-only-1",
	"reasoning_effort":"",
	"service_tier":""
}`

func TestClassifyUsageControlPayload(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    usageControlPayload
	}{
		{
			name:    "refresh control",
			payload: `{"refresh":true}`,
			want:    usageControlRefresh,
		},
		{
			name:    "support_refresh control",
			payload: `{"support_refresh":true}`,
			want:    usageControlSupportRefresh,
		},
		{
			name:    "top-level single-key state_only control",
			payload: `{"state_only":true}`,
			want:    usageControlStateOnly,
		},
		{
			name:    "refresh false is not control",
			payload: `{"refresh":false}`,
			want:    usageControlNone,
		},
		{
			name:    "support_refresh false is not control",
			payload: `{"support_refresh":false}`,
			want:    usageControlNone,
		},
		{
			name:    "top-level state_only false is not control",
			payload: `{"state_only":false}`,
			want:    usageControlNone,
		},
		{
			name:    "multi-key boolean map is not control",
			payload: `{"refresh":true,"support_refresh":true}`,
			want:    usageControlNone,
		},
		{
			name:    "minimal fail.state_only control",
			payload: `{"fail":{"state_only":true}}`,
			want:    usageControlStateOnly,
		},
		{
			name:    "full CPA v8.1.29 state_only queuedUsageDetail",
			payload: fullCPAv8129StateOnlyPayload,
			want:    usageControlStateOnly,
		},
		{
			name:    "fail.state_only with empty iterations and measurements slices",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":true},"iterations":[],"measurements":[]}`,
			want:    usageControlStateOnly,
		},
		{
			name:    "fail.state_only with positive nested tokens is preserved",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":403,"state_only":true},"tokens":{"input_tokens":120,"output_tokens":0,"total_tokens":120}}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive top-level token field is preserved",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":403,"state_only":true},"input_tokens":12}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive top-level total alias is preserved",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":403,"state_only":true},"total":5}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive string-encoded token is preserved",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":403,"state_only":true},"tokens":{"output_tokens":"7"}}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive usage container is preserved",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":403,"state_only":true},"usage":{"prompt_tokens":40}}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive token_breakdown reasoning tokens is preserved",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":403,"state_only":true},"token_breakdown":{"schema_version":2,"quality":"complete","total_tokens":5,"input":{"total_tokens":0},"output":{"total_tokens":5,"reasoning_tokens":5}}}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive web_search_requests is preserved",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":true},"web_search_requests":1}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive image_count is preserved",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":true},"image_count":1}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with positive cost_details is preserved",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":true},"cost_details":{"total_cost_usd":0.001}}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with non-empty iterations is preserved",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":true},"iterations":[{"index":0}]}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only with non-empty measurements is preserved",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":true},"measurements":[{"name":"tool","value":1}]}`,
			want:    usageControlNone,
		},
		{
			name:    "fail.state_only false is real failure",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":429,"body":"rate limited","state_only":false}}`,
			want:    usageControlNone,
		},
		{
			name:    "fail without state_only is real failure",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":429,"body":"rate limited"}}`,
			want:    usageControlNone,
		},
		{
			name:    "state_only inside fail.body string must not match",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","failed":true,"fail":{"status_code":429,"body":"{\"state_only\":true}"}}`,
			want:    usageControlNone,
		},
		{
			name:    "non-boolean fail.state_only string must not match",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":"true"}}`,
			want:    usageControlNone,
		},
		{
			name:    "non-boolean fail.state_only number must not match",
			payload: `{"failed":true,"fail":{"status_code":403,"state_only":1}}`,
			want:    usageControlNone,
		},
		{
			name:    "non-object fail must not match",
			payload: `{"failed":true,"fail":"state_only"}`,
			want:    usageControlNone,
		},
		{
			name:    "explicit failed false must not be dropped",
			payload: `{"failed":false,"fail":{"state_only":true}}`,
			want:    usageControlNone,
		},
		{
			name:    "explicit success true must not be dropped",
			payload: `{"success":true,"fail":{"state_only":true}}`,
			want:    usageControlNone,
		},
		{
			name:    "explicit ok true must not be dropped",
			payload: `{"ok":true,"fail":{"state_only":true}}`,
			want:    usageControlNone,
		},
		{
			name:    "explicit top-level HTTP 200 without failure bool must not be dropped",
			payload: `{"status_code":200,"fail":{"state_only":true}}`,
			want:    usageControlNone,
		},
		{
			name:    "malformed truncated JSON containing state_only must not be dropped",
			payload: `{"fail":{"state_only":true`,
			want:    usageControlNone,
		},
		{
			name:    "trailing garbage JSON containing state_only must not be dropped",
			payload: `{"fail":{"state_only":true}} trailing`,
			want:    usageControlNone,
		},
		{
			name:    "JSON array containing fail.state_only must not be dropped",
			payload: `[{"fail":{"state_only":true}}]`,
			want:    usageControlNone,
		},
		{
			name:    "normal usage event",
			payload: `{"timestamp":"2026-12-17T00:00:00Z","model":"gpt-5.4","tokens":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`,
			want:    usageControlNone,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyUsageControlPayload(tc.payload); got != tc.want {
				t.Fatalf("classifyUsageControlPayload(%s) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

func TestManagerDropsCPAStateOnlyNotificationsWithoutDeadLetterOrSnapshotClear(t *testing.T) {
	db := newTestStore(t)
	cfg := testConfig(t, "http")
	manager := NewManager(cfg, db)
	handler := &recordingUsageHandler{}
	manager.SetUsageEventHandler(handler)

	manager.snapshotResolver.baseURL = "http://cpa.local:8317"
	manager.snapshotResolver.managementKey = "management-key"
	manager.snapshotResolver.expiresAt = time.Now().Add(time.Minute)
	manager.snapshotResolver.snapshots = map[string]authSnapshot{
		"auth-1": {Account: "alice@example.com"},
	}

	// Batch containing only state-only notifications must produce zero events,
	// zero dead letters, zero handler callbacks, and must not clear snapshots.
	if err := manager.processItems(context.Background(), RuntimeConfig{}, []string{
		fullCPAv8129StateOnlyPayload,
		`{"fail":{"state_only":true}}`,
		`{"state_only":true}`,
	}); err != nil {
		t.Fatalf("process state-only batch: %v", err)
	}

	events, deadLetters, err := db.Counts(context.Background())
	if err != nil {
		t.Fatalf("counts after state-only batch: %v", err)
	}
	if events != 0 || deadLetters != 0 {
		t.Fatalf("counts after state-only batch = %d/%d, want 0/0", events, deadLetters)
	}
	if len(handler.events) != 0 {
		t.Fatalf("handler received events for state-only batch: %#v", handler.events)
	}
	status := manager.Status()
	if status.PendingItems != 0 || status.TotalInserted != 0 || status.DeadLetters != 0 {
		t.Fatalf("unexpected status after state-only batch: %+v", status)
	}
	if manager.snapshotResolver.baseURL == "" || len(manager.snapshotResolver.snapshots) != 1 {
		t.Fatalf("state-only batch unexpectedly cleared snapshot cache: %#v", manager.snapshotResolver)
	}

	realFailurePayload := `{
		"request_id":"real-fail-429",
		"timestamp":"2026-12-17T00:01:00Z",
		"provider":"antigravity",
		"model":"claude-sonnet-4-6",
		"endpoint":"POST /v1/messages",
		"failed":true,
		"fail":{"status_code":429,"body":"rate limited","state_only":false}
	}`
	stateOnlyWithTokensPayload := `{
		"request_id":"state-only-with-tokens",
		"timestamp":"2026-12-17T00:01:01Z",
		"provider":"antigravity",
		"model":"claude-sonnet-4-6",
		"endpoint":"POST /v1/messages",
		"failed":true,
		"fail":{"status_code":403,"body":"account suspended","state_only":true},
		"tokens":{"input_tokens":120,"output_tokens":0,"total_tokens":120}
	}`
	normalSuccessPayload := `{
		"request_id":"normal-ok",
		"timestamp":"2026-12-17T00:01:02Z",
		"provider":"codex",
		"model":"gpt-5.4",
		"endpoint":"POST /v1/responses",
		"tokens":{"input_tokens":10,"output_tokens":20,"total_tokens":30}
	}`
	malformedStateOnlyPayload := `{"fail":{"state_only":true`

	wantRealFailure, err := usage.NormalizeRaw([]byte(realFailurePayload))
	if err != nil {
		t.Fatalf("normalize realFailurePayload: %v", err)
	}
	wantWithTokens, err := usage.NormalizeRaw([]byte(stateOnlyWithTokensPayload))
	if err != nil {
		t.Fatalf("normalize stateOnlyWithTokensPayload: %v", err)
	}
	wantNormal, err := usage.NormalizeRaw([]byte(normalSuccessPayload))
	if err != nil {
		t.Fatalf("normalize normalSuccessPayload: %v", err)
	}

	if err := manager.processItems(context.Background(), RuntimeConfig{}, []string{
		fullCPAv8129StateOnlyPayload,
		realFailurePayload,
		stateOnlyWithTokensPayload,
		normalSuccessPayload,
		malformedStateOnlyPayload,
	}); err != nil {
		t.Fatalf("process mixed batch: %v", err)
	}

	events, deadLetters, err = db.Counts(context.Background())
	if err != nil {
		t.Fatalf("counts after mixed batch: %v", err)
	}
	if events != 3 || deadLetters != 1 {
		t.Fatalf("counts after mixed batch = %d/%d, want 3/1", events, deadLetters)
	}
	if len(handler.events) != 3 {
		t.Fatalf("handler events len = %d, want 3", len(handler.events))
	}
	gotHashes := map[string]bool{}
	for _, ev := range handler.events {
		gotHashes[ev.EventHash] = true
	}
	for name, wantHash := range map[string]string{
		"realFailure":         wantRealFailure.EventHash,
		"stateOnlyWithTokens": wantWithTokens.EventHash,
		"normalSuccess":       wantNormal.EventHash,
	} {
		if !gotHashes[wantHash] {
			t.Fatalf("missing expected %s event hash %q in handler events %#v", name, wantHash, gotHashes)
		}
	}
	if manager.snapshotResolver.baseURL == "" || len(manager.snapshotResolver.snapshots) != 1 {
		t.Fatalf("mixed batch without refresh unexpectedly cleared snapshot cache: %#v", manager.snapshotResolver)
	}

	// Regression: refresh control still clears snapshots without creating events.
	if err := manager.processItems(context.Background(), RuntimeConfig{}, []string{`{"refresh":true}`}); err != nil {
		t.Fatalf("process refresh control: %v", err)
	}
	if manager.snapshotResolver.baseURL != "" || manager.snapshotResolver.snapshots != nil {
		t.Fatalf("refresh control did not clear snapshot cache: %#v", manager.snapshotResolver)
	}
	events, deadLetters, err = db.Counts(context.Background())
	if err != nil {
		t.Fatalf("counts after refresh: %v", err)
	}
	if events != 3 || deadLetters != 1 {
		t.Fatalf("counts after refresh = %d/%d, want 3/1", events, deadLetters)
	}
}

type syncRecordingUsageHandler struct {
	mu     sync.Mutex
	events []usage.Event
}

func (h *syncRecordingUsageHandler) HandleUsageEvents(_ context.Context, _ RuntimeConfig, events []usage.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, events...)
}

func (h *syncRecordingUsageHandler) snapshot() []usage.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]usage.Event(nil), h.events...)
}

func TestManagerHTTPQueueFiltersCPAStateOnlyNotificationEndToEnd(t *testing.T) {
	db := newTestStore(t)
	cfg := testConfig(t, "http")
	handler := &syncRecordingUsageHandler{}

	normalPayload := `{
		"request_id":"http-normal-1",
		"timestamp":"2026-12-17T00:02:00Z",
		"provider":"codex",
		"model":"gpt-5.4",
		"endpoint":"POST /v1/responses",
		"tokens":{"input_tokens":8,"output_tokens":4,"total_tokens":12}
	}`
	var served atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if served.CompareAndSwap(false, true) {
			_ = json.NewEncoder(w).Encode([]json.RawMessage{
				json.RawMessage(fullCPAv8129StateOnlyPayload),
				json.RawMessage(normalPayload),
			})
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer upstream.Close()

	manager := NewManager(cfg, db)
	manager.SetUsageEventHandler(handler)
	manager.Start(context.Background(), RuntimeConfig{
		CPAUpstreamURL: upstream.URL,
		ManagementKey:  "management-key",
	})
	t.Cleanup(func() {
		_ = manager.StopAndWait(context.Background())
	})

	waitFor(t, func() bool {
		return len(handler.snapshot()) == 1
	})
	if err := manager.StopAndWait(context.Background()); err != nil {
		t.Fatalf("StopAndWait: %v", err)
	}
	events, deadLetters, err := db.Counts(context.Background())
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if events != 1 || deadLetters != 0 {
		t.Fatalf("counts = %d/%d, want 1/0", events, deadLetters)
	}
	got := handler.snapshot()
	if len(got) != 1 || got[0].Failed {
		t.Fatalf("handler events = %#v, want 1 non-failed normal event", got)
	}
}
