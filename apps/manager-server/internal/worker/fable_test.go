package worker

import (
	"context"
	"database/sql"
	"encoding/json"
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
