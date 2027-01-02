package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

// RoutingAccount is one enabled credential in a provider's routing order.
// Higher priority is preferred by CLIProxyAPI, so index 0 receives traffic first,
// shared with the accounts after it that have the same priority.
type RoutingAccount struct {
	Fable *FableQuota `json:"fable,omitempty"`
	// Plan is the subscription, such as plan_max, once it is known.
	Plan        string   `json:"plan,omitempty"`
	Name        string   `json:"name"`
	AuthIndex   string   `json:"auth_index"`
	Priority    int      `json:"priority"`
	Tier        string   `json:"tier,omitempty"`
	CycleEndMS  *int64   `json:"cycle_end_ms,omitempty"`
	UsedPercent *float64 `json:"used_percent,omitempty"`
	Pinned      bool     `json:"pinned,omitempty"`
	// Share is the percentage of the provider's traffic steered to an account
	// that is balanced with others at the same priority.
	Share int `json:"share,omitempty"`
	// QuotaUnknown marks an account ranked without a current quota observation.
	QuotaUnknown bool `json:"quota_unknown,omitempty"`
	// QuotaError is the latest failed quota read, kept until one succeeds, with
	// the HTTP status when there was one (401 means the sign-in was rejected).
	QuotaError       string `json:"quota_error,omitempty"`
	QuotaErrorStatus int    `json:"quota_error_status,omitempty"`

	// Internal monotonic rank reported to routing_health.go so multi-tier
	// schedulers can verify their own ordering invariant without exposing
	// internal scheduling state in the public API.
	orderChecked bool
	orderTier    int
	orderKey     int64
}

// RoutingStatus is the last observed state of one provider's priority worker,
// so the panel can show what routing is doing without reading logs.
type RoutingStatus struct {
	fableChecked    int64
	fableFailed     bool
	Enabled         bool   `json:"enabled"`
	Strategy        string `json:"strategy"`
	LastPollAtMS    int64  `json:"last_poll_at_ms"`
	LastAppliedAtMS int64  `json:"last_applied_at_ms"`
	LastError       string `json:"last_error,omitempty"`
	// Warning describes a degraded but working order, such as accounts ranked
	// without a current quota. LastError means the automatic order is paused.
	Warning string           `json:"warning,omitempty"`
	Order   []RoutingAccount `json:"order"`
	Pin     *RoutingPin      `json:"pin,omitempty"`
}

var routingState struct {
	mu     sync.RWMutex
	status map[string]RoutingStatus
}

// CurrentRoutingStatus returns a copy of every provider's routing status.
func CurrentRoutingStatus() map[string]RoutingStatus {
	routingState.mu.RLock()
	defer routingState.mu.RUnlock()
	out := make(map[string]RoutingStatus, len(routingState.status))
	for provider, status := range routingState.status {
		status.Order = append([]RoutingAccount(nil), status.Order...)
		status.Pin = copyRoutingPin(status.Pin)
		out[provider] = status
	}
	return out
}

func updateRoutingStatus(provider string, mutate func(*RoutingStatus)) {
	routingState.mu.Lock()
	defer routingState.mu.Unlock()
	if routingState.status == nil {
		routingState.status = map[string]RoutingStatus{}
	}
	status := routingState.status[provider]
	mutate(&status)
	routingState.status[provider] = status
}

// currentPriority reads the priority CLIProxyAPI currently holds for a file.
// The auth-file client decodes with UseNumber, so numbers arrive as json.Number.
func currentPriority(file cpaauthfiles.File) (int, bool) {
	switch v := file.Raw["priority"].(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n), true
		}
	case float64:
		return int(v), true
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err == nil {
			return n, true
		}
	}
	return 0, false
}

// currentWeight reads the routing weight CLIProxyAPI currently holds for a file.
func currentWeight(file cpaauthfiles.File) (int, bool) {
	number, ok := file.Raw["weight"].(json.Number)
	if !ok {
		return 0, false
	}
	weight, err := number.Int64()
	return int(weight), err == nil
}

// patchAuthFilePriority sets only the priority field of one credential through
// the CPA management API. It never touches enabled state or tokens.
func patchAuthFilePriority(ctx context.Context, client *http.Client, setup store.Setup, file cpaauthfiles.File, priority int) error {
	return patchAuthFileRouting(ctx, client, setup, file, map[string]any{"priority": priority})
}

func patchAuthFileRouting(ctx context.Context, client *http.Client, setup store.Setup, file cpaauthfiles.File, fields map[string]any) error {
	body := map[string]any{"name": file.ID}
	if file.ID == "" {
		body["name"] = file.Name
	}
	for key, value := range fields {
		body[key] = value
	}
	raw, err := cpaManagementCall(ctx, client, setup, http.MethodPatch, "/v8/management/credentials/fields", body)
	if err != nil {
		return fmt.Errorf("priority update: %w", err)
	}
	var status struct {
		Status string `json:"status"`
		OK     *bool  `json:"ok"`
	}
	if json.Unmarshal(raw, &status) != nil || (status.OK != nil && !*status.OK) || (status.Status != "" && !strings.EqualFold(status.Status, "ok")) {
		return fmt.Errorf("priority update rejected")
	}
	return nil
}
