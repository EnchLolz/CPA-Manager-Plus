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
	missing        bool
	rejected       bool
}

type fableReader interface {
	LatestFableResponse(context.Context, string, string, int64, int64) (store.FableResponse, error)
}

func fableQuota(r store.FableResponse, now int64) *FableQuota {
	if r.At <= 0 || r.At > now {
		return nil
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(r.Headers, &raw)
	headers := map[string]string{}
	for k, v := range raw {
		var value string
		if json.Unmarshal(v, &value) != nil {
			var values []string
			if json.Unmarshal(v, &values) != nil || len(values) != 1 {
				continue
			}
			value = values[0]
		}
		headers[strings.ToLower(k)] = strings.TrimSpace(value)
	}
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
	for i, a := range s.Order {
		r, err := w.usage.LatestFableResponse(ctx, a.Name, a.AuthIndex, now-(7*24*time.Hour).Milliseconds(), now)
		if err != nil {
			failed = true
			s.Order[i].Fable = nil
			continue
		}
		s.Order[i].Fable = fableQuota(r, now)
	}
	// The Claude worker serializes pin changes, polls and local ledger reads.
	updateRoutingStatus("claude", func(status *RoutingStatus) {
		status.Order = s.Order
		status.fableChecked = now
		status.fableFailed = failed
	})
}
