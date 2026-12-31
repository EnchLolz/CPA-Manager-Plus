package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	_ "modernc.org/sqlite"
)

func TestFableResponseEvidence(t *testing.T) {
	const now int64 = 1797379200000
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE usage_events(id INTEGER PRIMARY KEY,timestamp_ms INTEGER,auth_file_snapshot TEXT, auth_index TEXT, provider TEXT, model TEXT,failed INTEGER,fail_status_code INTEGER,raw_json TEXT,fail_body TEXT)`)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, model string, at int64, code int, h, body string) {
		_, err := db.Exec(`INSERT INTO usage_events VALUES(NULL,?,?,'abc','claude',?,?,?,?,?)`, at, name, model, code != 200, code, `{"api_key":"private","response_headers":`+h+`}`, body)
		if err != nil {
			t.Fatal(err)
		}
	}
	const fable = "claude-fable-5-2"
	const weekly = `{"Anthropic-Ratelimit-Unified-7d-Status":["allowed"],"Anthropic-Ratelimit-Unified-7d_oi-Status":["rejected"],"Anthropic-Ratelimit-Unified-7d_oi-Utilization":["1.01"],"Anthropic-Ratelimit-Unified-7d_oi-Reset":["1797537600"]}`
	put("private", fable, now-3000, 429, weekly, "")
	put("other", fable, now-2000, 200, "{}", "")
	put("private", "claude-opus-5-5", now-1000, 200, "{}", "")
	previous := CurrentRoutingStatus()["claude"]
	defer updateRoutingStatus("claude", func(s *RoutingStatus) { *s = previous })
	updateRoutingStatus("claude", func(s *RoutingStatus) {
		*s = RoutingStatus{Enabled: true, Order: []RoutingAccount{{Name: "private", AuthIndex: "abc"}}}
	})
	w := ClaudeQuotaWorker{usage: store.New(db), now: func() time.Time { return time.UnixMilli(now) }, resetPriority: true}
	read := func() (*FableQuota, *fableHealth) {
		w.refreshFable(context.Background())
		s := CurrentRoutingStatus()["claude"]
		h := summarizeRouting(s)
		data, _ := json.Marshal(h)
		if h.Fable == nil || h.Fable.Failed || strings.Contains(string(data), "private") || s.Order[0].Fable == nil {
			t.Fatalf("bad health %s", data)
		}
		return s.Order[0].Fable, h.Fable
	}
	q, h := read()
	if q.Block != "weekly" || q.ResetMS != 1797537600000 || q.Remaining == nil || *q.Remaining != 0 || h.Weekly != 1 || h.Rejected != 1 || h.Mismatch != 0 {
		t.Fatal(q, h)
	}
	if x := fableQuota(store.FableResponse{At: now, Status: 429, Headers: []byte(weekly)}, q.ResetMS); x.Block != "" || x.Remaining != nil {
		t.Fatal(x)
	}
	put("private", fable, now, 429, "{}", `{"error":{"details":{"error_code":"credits_required"}}}`)
	q, h = read()
	if q.Block != "credits" || q.Remaining != nil || h.Credits != 1 {
		t.Fatal(q, h)
	}
	const session = `{"anthropic-ratelimit-unified-7d_oi-utilization":"0.48","anthropic-ratelimit-unified-7d_oi-reset":"1797764400","anthropic-ratelimit-unified-5h-status":"rejected","anthropic-ratelimit-unified-5h-reset":"1797390600"}`
	put("private", fable, now, 429, session, "")
	q, h = read()
	if q.Block != "session" || q.Remaining == nil || *q.Remaining != 52 || h.Session != 1 || q.BlockedUntilMS != 1797390600000 {
		t.Fatal(q, h)
	}
	put("private", fable, now, 429, "{}", "")
	q, h = read()
	if h.Mismatch != 1 || q.Remaining != nil {
		t.Fatal(q, h)
	}
	put("private", fable, now, 200, session, "")
	q, h = read()
	if q.Block != "" || h.Rejected != 0 || *q.Remaining != 52 {
		t.Fatal(q, h)
	}
	put("private", fable, now, 200, "{}", "")
	q, h = read()
	if h.Mismatch != 1 || q.Remaining != nil {
		t.Fatal(q, h)
	}
}

// Accounts that only serve other models must still show their Fable allowance.
func TestFableAllowanceFromAnyModel(t *testing.T) {
	const now int64 = 1797379200000
	reset := now/1000 + 86400
	scopes := func(value string) []byte {
		header, _ := json.Marshal(map[string][]string{"Anthropic-Ratelimit-Unified-Usage-Scopes": {value}})
		return header
	}
	other := func(used string, resets int64, atLimit bool) store.FableResponse {
		return store.FableResponse{At: now - 1000, Headers: scopes(fmt.Sprintf(
			`{"others":{"fable-id":{"utilization":%s,"resets_at":%d,"at_limit":%t}}}`, used, resets, atLimit))}
	}
	blocked := func(block string) *FableQuota {
		return &FableQuota{ObservedAtMS: now - 5000, Block: block, BlockedUntilMS: now + 1000, rejected: true}
	}
	for name, tc := range map[string]struct {
		before    *FableQuota
		response  store.FableResponse
		remaining int
		block     string
		reset     int64
	}{
		"no Fable requests yet":      {nil, other("0.18", reset, false), 82, "", reset * 1000},
		"used up":                    {nil, other("1.01", reset, true), 0, "weekly", reset * 1000},
		"idle since the week ended":  {nil, other("0.61", now/1000-60, false), 100, "", 0},
		"block that has been lifted": {blocked("weekly"), other("0.02", reset, false), 98, "", reset * 1000},
		"five-hour block stays":      {blocked("session"), other("0.4", reset, false), 60, "session", reset * 1000},
	} {
		got := withFableScope(tc.before, tc.response, "fable-id", now)
		if got.Remaining == nil || *got.Remaining != tc.remaining || got.Block != tc.block || got.ResetMS != tc.reset || got.NotIncluded {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := withFableScope(blocked("credits"), store.FableResponse{At: now, Headers: scopes(`{"others":{}}`)}, "fable-id", now); !got.NotIncluded || got.Block != "" {
		t.Errorf("a plan without Fable: %+v", got)
	}
	// A rejected Fable request after the last listing is the newer evidence.
	newer := &FableQuota{ObservedAtMS: now, Block: "weekly"}
	if got := withFableScope(newer, other("0.1", reset, false), "fable-id", now); got != newer || got.Remaining != nil {
		t.Errorf("older listing replaced newer evidence: %+v", got)
	}
	if got := withFableScope(nil, store.FableResponse{At: now, Headers: []byte("{}")}, "fable-id", now); got != nil {
		t.Errorf("no listing: %+v", got)
	}
}

func TestFableScopeIsLearnedFromFableRequests(t *testing.T) {
	const now int64 = 1797379200000
	usage := fakeFableReader{
		fable: map[string]store.FableResponse{"busy": {At: now - 9000, Status: 200, Headers: []byte(
			`{"Anthropic-Ratelimit-Unified-Usage-Scopes":"{\"claimed\":{\"usage_scope\":\"new-id\",\"utilization\":0.5,\"resets_at\":1797465600}}"}`)}},
		scopes: map[string]store.FableResponse{"idle": {At: now - 1000, Headers: []byte(
			`{"Anthropic-Ratelimit-Unified-Usage-Scopes":"{\"others\":{\"new-id\":{\"utilization\":0.25,\"resets_at\":1797465600}}}"}`)}},
	}
	previous := CurrentRoutingStatus()["claude"]
	defer updateRoutingStatus("claude", func(s *RoutingStatus) { *s = previous })
	updateRoutingStatus("claude", func(s *RoutingStatus) {
		*s = RoutingStatus{Enabled: true, Order: []RoutingAccount{{Name: "idle"}, {Name: "busy"}}}
	})
	w := ClaudeQuotaWorker{usage: usage, now: func() time.Time { return time.UnixMilli(now) }, resetPriority: true}
	w.refreshFable(context.Background())
	idle := CurrentRoutingStatus()["claude"].Order[0].Fable
	if idle == nil || idle.Remaining == nil || *idle.Remaining != 75 {
		t.Fatalf("idle account = %+v", idle)
	}
}

type fakeFableReader struct {
	fable, scopes map[string]store.FableResponse
}

func (f fakeFableReader) LatestFableResponse(_ context.Context, name, _ string, _, _ int64) (store.FableResponse, error) {
	return f.fable[name], nil
}

func (f fakeFableReader) LatestUsageScopes(_ context.Context, name, _ string, _, _ int64) (store.FableResponse, error) {
	return f.scopes[name], nil
}
