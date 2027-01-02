package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	quotasvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	// routingQuotaMaxAge bounds how long a weekly observation keeps ranking an
	// account whose quota can no longer be read. A weekly reset is fixed for its
	// cycle and usage only grows within it, so an observation stays a sound sort
	// key through the hour-long quota backoff, but not for a credential that has
	// stopped working.
	routingQuotaMaxAge = 2 * time.Hour

	// Empirical weekly share consumed by one full 5-hour session window:
	// Team 5x averages ~16.7% (6 windows = 30h), Pro 1x averages ~13.5% (7.4 windows = 37h).
	claudeTeamPctPerFiveHour = 16.7
	claudeProPctPerFiveHour  = 13.5

	// Weekly allowance of each plan relative to Pro. Measured on Kiwi over Nov-Dec
	// 2026 as API-equivalent usage per weekly percent: about $22 on Max 20x,
	// $11.50 on Team 5x and $2.70 on Pro. The plan names overstate the
	// difference, since 20x and 5x describe the 5-hour limit.
	claudeMaxWeeklySize  = 8.0
	claudeTeamWeeklySize = 4.0
	claudeProWeeklySize  = 1.0

	weeklyHours  = 168.0
	sessionHours = 5.0
	// Quota about to reset is worth spending now, but one account must not get
	// an unbounded weight in its final minutes.
	minWeeklyHours  = 1.0
	minSessionHours = 0.1

	// CPA forgets how it has spread sessions whenever a weight changes, and then
	// starts again from the largest account. Weights are kept until an account's
	// share is off by both of these.
	shareTolerancePoints   = 4.0
	shareToleranceRelative = 0.25
)

var errNoWeeklyQuotas = errors.New("reset priority unchanged: no current weekly quotas")

type quotaTier int

const (
	tierReady quotaTier = iota
	tierSessionExhausted
	tierUnknown
	tierWeeklyExhausted
)

type resetPriority struct {
	file     cpaauthfiles.File
	priority int
	tier     quotaTier
	// sortKey is the primary ascending sort key within tier.
	sortKey int64
	// pace is how fast a ready account should be used, in Pro-sized weekly
	// percent per hour.
	pace float64
	// weight is the account's share of the balanced pool in percent, or 0 for an
	// account outside it.
	weight int
	// weekly is the observation the account was ranked by; zero when unknown.
	weekly quotasvc.WindowInput
}

// currentWeekly returns an account's weekly window when it is recent enough to
// rank by and its cycle has not ended.
func currentWeekly(windows map[string]quotasvc.WindowInput, index string, now int64) (quotasvc.WindowInput, bool) {
	q, ok := windows[index]
	if !ok || index == "" || q.UsedPercent == nil || q.ObservedAtMS > now || now-q.ObservedAtMS > routingQuotaMaxAge.Milliseconds() {
		return quotasvc.WindowInput{}, false
	}
	if q.CycleEndMS != nil && *q.CycleEndMS <= now {
		return quotasvc.WindowInput{}, false
	}
	return q, true
}

// currentSession returns an account's 5-hour window when it is recent enough
// to classify the account as 5h-capped. If a previously active 5-hour cycle
// has already ended, the account remains 5h-capped with an idle (0%) window.
func currentSession(sessions map[string]quotasvc.WindowInput, index string, now int64) (quotasvc.WindowInput, bool) {
	q, ok := sessions[index]
	if !ok || index == "" || q.UsedPercent == nil || q.ObservedAtMS > now || now-q.ObservedAtMS > routingQuotaMaxAge.Milliseconds() {
		return quotasvc.WindowInput{}, false
	}
	if q.CycleEndMS != nil && *q.CycleEndMS <= now {
		zero := 0.0
		full := 100.0
		return quotasvc.WindowInput{
			ProviderWindowID: q.ProviderWindowID,
			WindowKind:       q.WindowKind,
			WindowMode:       "unknown",
			ObservedAtMS:     q.ObservedAtMS,
			DurationSeconds:  q.DurationSeconds,
			UsedPercent:      &zero,
			RemainingPercent: &full,
		}, true
	}
	return q, true
}

// resetSortKey orders by reset second; API timestamps jitter by milliseconds.
// An idle weekly window starts its cycle at the next request, so it resets
// after every running cycle.
func resetSortKey(q quotasvc.WindowInput) int64 {
	if q.CycleEndMS == nil {
		return math.MaxInt64
	}
	return *q.CycleEndMS / 1000
}

func claudePctPerFiveHour(file cpaauthfiles.File) float64 {
	if orgType, ok := file.Raw["organization_type"].(string); ok && strings.EqualFold(strings.TrimSpace(orgType), "claude_pro") {
		return claudeProPctPerFiveHour
	}
	if tier, ok := file.Raw["rate_limit_tier"].(string); ok && strings.EqualFold(strings.TrimSpace(tier), "default_claude_ai") {
		return claudeProPctPerFiveHour
	}
	return claudeTeamPctPerFiveHour
}

func claudeWeeklySize(file cpaauthfiles.File) float64 {
	tier, _ := file.Raw["rate_limit_tier"].(string)
	org, _ := file.Raw["organization_type"].(string)
	switch tier, org = strings.ToLower(strings.TrimSpace(tier)), strings.ToLower(strings.TrimSpace(org)); {
	case strings.HasSuffix(tier, "_20x"):
		return claudeMaxWeeklySize
	case strings.HasSuffix(tier, "_5x"):
		return claudeTeamWeeklySize
	case tier == "default_claude_ai" || org == "claude_pro":
		return claudeProWeeklySize
	case org == "claude_max":
		return claudeMaxWeeklySize
	default:
		return claudeTeamWeeklySize
	}
}

func hoursUntil(end *int64, now int64, idle, least float64) float64 {
	if end == nil {
		return idle
	}
	return math.Max(least, float64(*end-now)/float64(time.Hour/time.Millisecond))
}

// claudePace is the rate that would use up an account's weekly quota exactly at
// its reset, limited by what its current 5-hour window still allows. Steering
// traffic in proportion to it drains every account evenly, and favors quota
// that would otherwise expire.
func claudePace(file cpaauthfiles.File, weekly, session quotasvc.WindowInput, hasSession bool, now int64) float64 {
	pace := (100 - *weekly.UsedPercent) / hoursUntil(weekly.CycleEndMS, now, weeklyHours, minWeeklyHours)
	if hasSession {
		allowed := (100 - *session.UsedPercent) / 100 * claudePctPerFiveHour(file)
		pace = math.Min(pace, allowed/hoursUntil(session.CycleEndMS, now, sessionHours, minSessionHours))
	}
	return pace * claudeWeeklySize(file)
}

// balanceWeights turns paces into percentages for CPA's weighted round robin.
// It returns the weights CPA already has while they are still close enough.
// Every account keeps at least 1, because CPA never uses a weight of 0.
func balanceWeights(pool []resetPriority) []int {
	var pace, held float64
	for _, item := range pool {
		pace += item.pace
		weight, ok := currentWeight(item.file)
		if !ok || weight <= 0 {
			held = math.NaN()
		}
		held += float64(weight)
	}
	target, current := make([]int, len(pool)), make([]int, len(pool))
	keep := !math.IsNaN(held)
	for i, item := range pool {
		share := 100.0 / float64(len(pool))
		if pace > 0 {
			share = 100 * item.pace / pace
		}
		target[i] = int(math.Max(1, math.Round(share)))
		if keep {
			current[i], _ = currentWeight(item.file)
			drift := math.Abs(100*float64(current[i])/held - share)
			keep = drift <= math.Max(shareTolerancePoints, shareToleranceRelative*share)
		}
	}
	if keep {
		return current
	}
	return target
}

func routingTierLabel(tier quotaTier) string {
	switch tier {
	case tierReady:
		return "balanced"
	case tierSessionExhausted:
		return "5h full"
	case tierWeeklyExhausted:
		return "weekly full"
	default:
		return ""
	}
}

// planResetPriorities decides how CPA spreads sessions over the enabled Claude
// credentials:
//  1. Accounts with quota left share the top priority. CPA spreads sessions over
//     them by weight, in proportion to claudePace.
//  2. 5h-exhausted accounts by earliest 5h reset.
//  3. Accounts with unknown weekly quota in their current priority order.
//  4. Weekly-exhausted accounts by earliest weekly reset.
//
// A manual pin goes first, alone, unless its weekly or 5-hour limit is known to
// be exhausted.
func planResetPriorities(files []cpaauthfiles.File, windows map[string]quotasvc.WindowInput, sessions map[string]quotasvc.WindowInput, now int64, pinned string) ([]resetPriority, error) {
	pool, rest := []resetPriority{}, []resetPriority{}
	known := 0
	for _, file := range files {
		if !strings.EqualFold(file.Provider, "claude") || file.Disabled {
			continue
		}
		item := resetPriority{file: file, tier: tierUnknown}
		if weekly, ok := currentWeekly(windows, file.AuthIndex, now); ok {
			known++
			item.weekly = weekly
			session, hasSession := currentSession(sessions, file.AuthIndex, now)
			switch {
			case *weekly.UsedPercent >= 100:
				item.tier, item.sortKey = tierWeeklyExhausted, resetSortKey(weekly)
			case hasSession && *session.UsedPercent >= 100:
				item.tier, item.sortKey = tierSessionExhausted, resetSortKey(session)
			default:
				item.tier, item.pace = tierReady, claudePace(file, weekly, session, hasSession, now)
				pool = append(pool, item)
				continue
			}
		}
		rest = append(rest, item)
	}
	if known == 0 && len(rest) > 0 && pinned == "" {
		return nil, errNoWeeklyQuotas
	}
	for i, weight := range balanceWeights(pool) {
		pool[i].weight, pool[i].sortKey = weight, -int64(weight)
	}
	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].weight != pool[j].weight {
			return pool[i].weight > pool[j].weight
		}
		return pool[i].file.Name < pool[j].file.Name
	})
	sort.SliceStable(rest, func(i, j int) bool {
		a, b := rest[i], rest[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.tier == tierUnknown {
			pa, _ := currentPriority(a.file)
			pb, _ := currentPriority(b.file)
			if pa != pb {
				return pa > pb
			}
		} else if a.sortKey != b.sortKey {
			return a.sortKey < b.sortKey
		}
		return a.file.Name < b.file.Name
	})
	// Priorities count up from the back. The whole pool shares one.
	top := (len(rest) + 1) * 10
	for i := range pool {
		pool[i].priority = top
	}
	for i := range rest {
		rest[i].priority = (len(rest) - i) * 10
	}
	ranked := pinFirst(append(pool, rest...), func(item resetPriority) bool {
		return pinned != "" && item.file.AuthIndex == pinned && item.tier != tierWeeklyExhausted && item.tier != tierSessionExhausted
	})
	if len(ranked) > 0 && pinned != "" && ranked[0].file.AuthIndex == pinned {
		ranked[0].priority = top + 10
	}
	return ranked, nil
}

// poolShares returns each account's percentage of its provider's traffic when
// several accounts share the top priority, and zeros when one account is alone.
func poolShares(plan []resetPriority) []int {
	shares := make([]int, len(plan))
	total, members := 0, 0
	for _, item := range plan {
		if item.priority == plan[0].priority {
			total += item.weight
			members++
		}
	}
	for i, item := range plan {
		if members > 1 && item.priority == plan[0].priority && total > 0 {
			shares[i] = int(math.Max(1, math.Round(100*float64(item.weight)/float64(total))))
		}
	}
	return shares
}

// routingWarning describes accounts ranked without a current quota. When none
// has one, the order is CPA's current order with only the pin moved.
func routingWarning(plan []resetPriority) (warning string, paused bool) {
	unknown := 0
	for _, item := range plan {
		if item.tier == tierUnknown {
			unknown++
		}
	}
	switch {
	case unknown == 0:
		return "", false
	case unknown == len(plan):
		return "no current weekly quotas: kept the current order with the pinned account first", true
	case unknown == 1:
		return "1 account has no current weekly quota and is ranked after accounts with quota left", false
	default:
		return fmt.Sprintf("%d accounts have no current weekly quota and are ranked after accounts with quota left", unknown), false
	}
}

// refreshPin schedules expiration for temporary pins and clears pins on
// credentials that are no longer enabled.
func (w *ClaudeQuotaWorker) refreshPin(files []cpaauthfiles.File, now int64) {
	if w.pin == nil {
		return
	}
	before := *w.pin
	if _, ok := enabledCredential(files, "claude", w.pin.AuthIndex); !ok {
		log.Printf("[claude-reset-priority] pin on %s cleared: credential is no longer enabled", w.pin.Name)
		w.pin = nil
	} else if !w.pin.Persistent && w.pin.UntilMS > 0 && now >= w.pin.UntilMS {
		log.Printf("[claude-reset-priority] pin on %s ended at its weekly reset", w.pin.Name)
		w.pin = nil
	} else if q, ok := w.weekly[w.pin.AuthIndex]; ok && !w.pin.Persistent && w.pin.UntilMS == 0 && q.CycleEndMS != nil && *q.CycleEndMS > now {
		w.pin.UntilMS = *q.CycleEndMS
	}
	if w.pin == nil || *w.pin != before {
		saveRoutingPin(w.pinPath, w.pin)
	}
}

func (w *ClaudeQuotaWorker) setPin(ctx context.Context, authIndex string, persistent bool) error {
	setup, ok, err := w.config.ResolveSetup(ctx)
	if err != nil || !ok {
		return fmt.Errorf("CPA connection unavailable")
	}
	files, err := cpaauthfiles.New(w.client).Fetch(ctx, setup.CPAUpstreamURL, setup.ManagementKey)
	if err != nil {
		return fmt.Errorf("account inventory unavailable")
	}
	if authIndex == "" {
		if w.pin != nil {
			log.Printf("[claude-reset-priority] pin on %s cleared", w.pin.Name)
		}
		w.pin = nil
	} else {
		file, ok := enabledCredential(files, "claude", authIndex)
		if !ok {
			return ErrRoutingPinTarget
		}
		w.pin = &RoutingPin{AuthIndex: file.AuthIndex, Name: file.Name, PinnedAtMS: w.now().UnixMilli(), Persistent: persistent}
		log.Printf("[claude-reset-priority] pinned %s first", file.Name)
	}
	saveRoutingPin(w.pinPath, w.pin)
	// Ordering problems are reported in the routing status like a regular poll.
	_ = w.applyAndReport(ctx, setup, files)
	return nil
}

func (w *ClaudeQuotaWorker) applyAndReport(ctx context.Context, setup store.Setup, files []cpaauthfiles.File) error {
	err := w.applyResetPriority(ctx, setup, files)
	w.refreshFable(ctx)
	updateRoutingStatus("claude", func(status *RoutingStatus) {
		if err != nil {
			status.LastError = err.Error()
		} else {
			status.LastError = ""
		}
	})
	return err
}

func (w *ClaudeQuotaWorker) applyResetPriority(ctx context.Context, setup store.Setup, files []cpaauthfiles.File) error {
	now := w.now().UnixMilli()
	w.refreshPin(files, now)
	pinned := pinnedAuthIndex(w.pin)
	updateRoutingStatus("claude", func(status *RoutingStatus) { status.Pin = copyRoutingPin(w.pin) })
	plan, planErr := planResetPriorities(files, w.weekly, w.session, now, pinned)
	if planErr != nil {
		updateRoutingStatus("claude", func(status *RoutingStatus) { status.Warning = "" })
		return planErr
	}
	warning, paused := routingWarning(plan)
	if paused {
		// Reported as an error so the panel shows automatic ordering as paused.
		planErr, warning = errors.New(warning), ""
	}
	if warning != w.lastWarning {
		if warning != "" {
			log.Printf("[claude-reset-priority] %s", warning)
		}
		w.lastWarning = warning
	}
	order := make([]RoutingAccount, 0, len(plan))
	shares := poolShares(plan)
	for i, item := range plan {
		failure := w.retries[item.file.AuthIndex]
		orderKey := item.sortKey
		if item.tier == tierUnknown {
			orderKey = 0
		}
		order = append(order, RoutingAccount{
			Name: item.file.Name, AuthIndex: item.file.AuthIndex, Priority: item.priority,
			Tier: routingTierLabel(item.tier), CycleEndMS: item.weekly.CycleEndMS, UsedPercent: item.weekly.UsedPercent,
			Pinned: item.file.AuthIndex == pinned, QuotaUnknown: item.tier == tierUnknown,
			QuotaError: failure.Error, QuotaErrorStatus: failure.Status, Share: shares[i],
			orderChecked: true, orderTier: int(item.tier), orderKey: orderKey,
		})
	}
	updateRoutingStatus("claude", func(status *RoutingStatus) {
		status.Order = order
		status.Warning = warning
		status.LastAppliedAtMS = now
	})
	for _, item := range plan {
		fields := map[string]any{}
		if current, ok := currentPriority(item.file); !ok || current != item.priority {
			fields["priority"] = item.priority
		}
		if current, ok := currentWeight(item.file); item.weight > 0 && (!ok || current != item.weight) {
			fields["weight"] = item.weight
		}
		if len(fields) == 0 {
			continue
		}
		if err := patchAuthFileRouting(ctx, w.client, setup, item.file, fields); err != nil {
			return fmt.Errorf("reset priority: %w", err)
		}
		log.Printf("[claude-reset-priority] updated %s to %v", item.file.Name, fields)
	}
	return planErr
}
