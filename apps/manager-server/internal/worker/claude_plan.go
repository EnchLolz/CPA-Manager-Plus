package worker

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	claudeUsageURL   = "https://api.anthropic.com/api/oauth/usage"
	claudeProfileURL = "https://api.anthropic.com/api/oauth/profile"
	// Plans rarely change, and a profile request counts toward the same limits as
	// a quota request.
	claudePlanMaxAge = 24 * time.Hour
	claudePlanRetry  = time.Hour
)

// claudePlan is an account's subscription. It is kept on disk, so every browser
// can tell accounts of the same person apart right after a restart.
type claudePlan struct {
	Plan string    `json:"plan,omitempty"`
	Next time.Time `json:"next"`
}

// refreshPlans looks up the plans that are unknown or a day old. It runs after
// routing is applied, which must not wait for it.
func (w *ClaudeQuotaWorker) refreshPlans(ctx context.Context, setup store.Setup, files []cpaauthfiles.File) {
	changed := false
	listed := map[string]bool{}
	for _, file := range files {
		if !strings.EqualFold(file.Provider, "claude") || file.AuthIndex == "" {
			continue
		}
		listed[file.AuthIndex] = true
		known := w.plans[file.AuthIndex]
		// A login that cannot read its quota cannot read its profile either.
		if file.Disabled || known.Next.After(w.now()) || w.retries[file.AuthIndex].Error != "" {
			continue
		}
		body, err := w.callClaude(ctx, setup, file, claudeProfileURL)
		if ctx.Err() != nil {
			return
		}
		known.Next = w.now().Add(claudePlanRetry)
		if err != nil {
			// Do not log provider bodies, tokens, or account identifiers.
			log.Printf("[claude-plan] plan lookup failed: %v", err)
		} else if plan := parseClaudePlan(body); plan != "" {
			known = claudePlan{Plan: plan, Next: w.now().Add(claudePlanMaxAge)}
		}
		w.plans[file.AuthIndex] = known
		changed = true
	}
	for index := range w.plans {
		if !listed[index] {
			delete(w.plans, index)
			changed = true
		}
	}
	if !changed {
		return
	}
	w.savePlans()
	updateRoutingStatus("claude", func(status *RoutingStatus) {
		order := append([]RoutingAccount(nil), status.Order...)
		for i := range order {
			order[i].Plan = w.plans[order[i].AuthIndex].Plan
		}
		status.Order = order
	})
}

// parseClaudePlan follows the panel's rules: personal flags describe the person,
// so they also appear on that person's Team login and only count without one.
func parseClaudePlan(raw json.RawMessage) string {
	var profile struct {
		Organization struct {
			Type   string `json:"organization_type"`
			Status string `json:"subscription_status"`
		} `json:"organization"`
		Account struct {
			Max *bool `json:"has_claude_max"`
			Pro *bool `json:"has_claude_pro"`
		} `json:"account"`
	}
	if json.Unmarshal(raw, &profile) != nil {
		return ""
	}
	pro, maxPlan := profile.Account.Pro, profile.Account.Max
	switch {
	case strings.EqualFold(profile.Organization.Type, "claude_team") && strings.EqualFold(profile.Organization.Status, "active"):
		return "plan_team"
	case maxPlan != nil && *maxPlan:
		return "plan_max"
	case pro != nil && *pro:
		return "plan_pro"
	case maxPlan != nil && pro != nil:
		return "plan_free"
	}
	return ""
}

func (w *ClaudeQuotaWorker) loadPlans(dataDir string) {
	w.plans = map[string]claudePlan{}
	if dataDir == "" {
		return
	}
	w.planPath = filepath.Join(dataDir, "claude-plans.json")
	raw, err := os.ReadFile(w.planPath)
	if err != nil {
		return
	}
	// An unreadable file only costs one new lookup per account.
	if json.Unmarshal(raw, &w.plans) != nil || w.plans == nil {
		w.plans = map[string]claudePlan{}
	}
}

func (w *ClaudeQuotaWorker) savePlans() {
	if w.planPath == "" {
		return
	}
	raw, err := json.Marshal(w.plans)
	if err == nil {
		err = os.WriteFile(w.planPath+".tmp", raw, 0600)
	}
	if err == nil {
		err = os.Rename(w.planPath+".tmp", w.planPath)
	}
	if err != nil {
		log.Print("[claude-plan] could not save plans")
	}
}
