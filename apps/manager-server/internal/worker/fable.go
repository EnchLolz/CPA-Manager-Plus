package worker

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

// The separate included allowance is observed on Fable requests. It is not
// the account's weekly percentage and does not determine routing priority.
type FableQuota struct {
	ObservedAtMS   int64  `json:"observed_at_ms"`
	Remaining      *int   `json:"remaining,omitempty"`
	ResetMS        int64  `json:"reset_ms,omitempty"`
	Block          string `json:"block,omitempty"`
	BlockedUntilMS int64  `json:"blocked_until_ms,omitempty"`
	// NotIncluded means the plan has no Fable allowance, such as Pro.
	NotIncluded bool `json:"not_included,omitempty"`
	missing     bool
	rejected    bool
}

type fableReader interface {
	LatestFableResponse(context.Context, string, string, int64, int64) (store.FableResponse, error)
	LatestUsageScopes(context.Context, string, string, int64, int64) (store.FableResponse, error)
}

const (
	// Every Claude response lists the account's model-scoped weekly allowances
	// under opaque ids, whichever model was asked. A Fable response names the one
	// it was charged to, which keeps this id current if Anthropic changes it.
	defaultFableScope = "264d05e766ec"
	scopeLookback     = 30 * 24 * time.Hour
)

type usageScope struct {
	Scope       string  `json:"usage_scope"`
	Utilization float64 `json:"utilization"`
	ResetsAt    int64   `json:"resets_at"`
	AtLimit     bool    `json:"at_limit"`
}

// usageScopes reads the allowances by id, and the id the request was charged to.
func usageScopes(raw []byte) (map[string]usageScope, string, bool) {
	var payload struct {
		Claimed *usageScope           `json:"claimed"`
		Others  map[string]usageScope `json:"others"`
	}
	value := fableHeaders(raw)["anthropic-ratelimit-unified-usage-scopes"]
	if value == "" || json.Unmarshal([]byte(value), &payload) != nil {
		return nil, "", false
	}
	scopes := map[string]usageScope{}
	for id, scope := range payload.Others {
		scopes[id] = scope
	}
	claimed := ""
	if payload.Claimed != nil && payload.Claimed.Scope != "" {
		claimed = payload.Claimed.Scope
		scopes[claimed] = *payload.Claimed
	}
	return scopes, claimed, true
}

// withFableScope updates what Fable requests showed with the allowance a newer
// response of any model listed. Only that keeps the reading current on accounts
// that currently serve other models.
func withFableScope(q *FableQuota, r store.FableResponse, scopeID string, now int64) *FableQuota {
	if r.At <= 0 || r.At > now || (q != nil && q.ObservedAtMS > r.At) {
		return q
	}
	scopes, _, ok := usageScopes(r.Headers)
	if !ok {
		return q
	}
	scope, included := scopes[scopeID]
	if !included {
		return &FableQuota{ObservedAtMS: r.At, NotIncluded: true}
	}
	if q == nil {
		q = &FableQuota{}
	}
	q.ObservedAtMS, q.missing = r.At, false
	// A five-hour block ends on its own. Any other one is settled by this reading.
	if q.Block != "session" {
		q.Block, q.BlockedUntilMS, q.rejected = "", 0, false
	}
	left := int(math.Round(100 * math.Min(1, math.Max(0, 1-scope.Utilization))))
	q.ResetMS = scope.ResetsAt * 1000
	switch {
	case q.ResetMS <= now:
		// The week ended and nothing has been served since, so the new one is full.
		left, q.ResetMS = 100, 0
	case scope.AtLimit:
		left = 0
		if q.Block == "" {
			q.Block, q.BlockedUntilMS = "weekly", q.ResetMS
		}
	}
	q.Remaining = &left
	return q
}

func fableHeaders(raw []byte) map[string]string {
	var values map[string]json.RawMessage
	_ = json.Unmarshal(raw, &values)
	headers := map[string]string{}
	for k, v := range values {
		var value string
		if json.Unmarshal(v, &value) != nil {
			var list []string
			if json.Unmarshal(v, &list) != nil || len(list) != 1 {
				continue
			}
			value = list[0]
		}
		headers[strings.ToLower(k)] = strings.TrimSpace(value)
	}
	return headers
}

func fableQuota(r store.FableResponse, now int64) *FableQuota {
	if r.At <= 0 || r.At > now {
		return nil
	}
	headers := fableHeaders(r.Headers)
	get := func(k string) string { return headers["anthropic-ratelimit-unified-"+k] }
	reset := func(key string, maxAge time.Duration) int64 {
		sec, err := strconv.ParseInt(get(key), 10, 64)
		if err != nil || sec <= 0 || sec > (r.At+maxAge.Milliseconds())/1000+1 {
			return 0
		}
		return sec * 1000
	}
	const week = 7 * 24 * time.Hour
	q := &FableQuota{ObservedAtMS: r.At}
	weekly := reset("7d_oi-reset", week)
	if weekly > now {
		q.ResetMS = weekly
		if used, err := strconv.ParseFloat(get("7d_oi-utilization"), 64); err == nil && used >= 0 && !math.IsInf(used, 0) {
			left := int(math.Round(100 * math.Max(0, 1-used)))
			q.Remaining = &left
		}
	}
	if r.Status == 429 {
		// Unrecognized rejections stay visible briefly without inventing a reset.
		q.Block = "unknown"
		q.BlockedUntilMS = r.At + (15 * time.Minute).Milliseconds()
		switch {
		case r.ErrorCode == "credits_required":
			q.Block = "credits"
			q.BlockedUntilMS = r.At + (24 * time.Hour).Milliseconds()
			q.ResetMS, q.Remaining = 0, nil
		case get("7d_oi-status") == "rejected" || get("representative-claim") == "seven_day_overage_included":
			if weekly == 0 {
				weekly = reset("reset", week)
			}
			if weekly > 0 {
				q.Block = "weekly"
				q.BlockedUntilMS = weekly
				if weekly > now {
					q.ResetMS = weekly
					q.Remaining = new(int)
				}
			}
		case get("5h-status") == "rejected" || get("representative-claim") == "five_hour":
			end := reset("5h-reset", 5*time.Hour)
			if end == 0 {
				end = reset("reset", 5*time.Hour)
			}
			if end > 0 {
				q.Block = "session"
				q.BlockedUntilMS = end
			}
		}
		if q.BlockedUntilMS <= now {
			q.Block = ""
			q.BlockedUntilMS = 0
		}
		q.rejected = q.BlockedUntilMS > now
	}
	// A successful request without usable allowance headers can signal provider drift.
	q.missing = r.Status != 429 && q.Remaining == nil && now-r.At < (time.Hour).Milliseconds() && (weekly == 0 || weekly > now)
	return q
}

// Refresh from the existing usage ledger only. No inference or quota calls.
func (w *ClaudeQuotaWorker) refreshFable(ctx context.Context) {
	if w.usage == nil || !w.resetPriority {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := w.now().UnixMilli()
	s := CurrentRoutingStatus()["claude"]
	failed := false
	scopeID := w.fableScope
	if scopeID == "" {
		scopeID = defaultFableScope
	}
	responses := make([]store.FableResponse, len(s.Order))
	readable := make([]bool, len(s.Order))
	newest := int64(0)
	for i, a := range s.Order {
		r, err := w.usage.LatestFableResponse(ctx, a.Name, a.AuthIndex, now-(7*24*time.Hour).Milliseconds(), now)
		if err != nil {
			failed = true
			continue
		}
		responses[i], readable[i] = r, true
		if _, claimed, ok := usageScopes(r.Headers); ok && claimed != "" && r.At > newest {
			newest, scopeID = r.At, claimed
		}
	}
	w.fableScope = scopeID
	for i, a := range s.Order {
		s.Order[i].Fable = nil
		if !readable[i] {
			continue
		}
		s.Order[i].Fable = fableQuota(responses[i], now)
		scopes, err := w.usage.LatestUsageScopes(ctx, a.Name, a.AuthIndex, now-scopeLookback.Milliseconds(), now)
		if err != nil {
			failed = true
			continue
		}
		s.Order[i].Fable = withFableScope(s.Order[i].Fable, scopes, scopeID, now)
	}
	// The Claude worker serializes pin changes, polls and local ledger reads.
	updateRoutingStatus("claude", func(status *RoutingStatus) {
		status.Order = s.Order
		status.fableChecked = now
		status.fableFailed = failed
	})
}
