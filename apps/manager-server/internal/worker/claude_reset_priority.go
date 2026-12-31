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

// routingQuotaMaxAge bounds how long a weekly observation keeps ranking an
// account whose quota can no longer be read. A weekly reset is fixed for its
// cycle and usage only grows within it, so an observation stays a sound sort
// key through the hour-long quota backoff, but not for a credential that has
// stopped working.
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
	fiveHourWindowMS         = int64(5 * time.Hour / time.Millisecond)

	// 5h-capped accounts with <= 24h of slack left stay ahead of Max flush
	// windows so they do not permanently lose irrecoverable 5-hour slots.
	cappedCriticalLaxitySec = int64(24 * time.Hour / time.Second)

	// Within normal 5h-capped accounts, an already-ticking partial 5h window
	// expiring within 2 hours finishes before opening an idle account.
	activeFiveHourFinishWindowMS = int64(2 * time.Hour / time.Millisecond)

	// Uncapped Max accounts enter their end-of-cycle flush window when
	// time-to-reset <= max(6h, remainingPercent / 3% per hour).
	maxFlushMinWindowMS  = int64(6 * time.Hour / time.Millisecond)
	maxFlushMSPerPercent = int64(20 * time.Minute / time.Millisecond)
)

var errNoWeeklyQuotas = errors.New("reset priority unchanged: no current weekly quotas")

type quotaTier int

const (
	tierCappedCritical quotaTier = iota
	tierUncappedFlush
	tierCappedActiveFinish
	tierCappedNormal
	tierUncappedNormal
	tierSessionExhausted
	tierUnknown
	tierWeeklyExhausted
)

type resetPriority struct {
	file     cpaauthfiles.File
	priority int
	tier     quotaTier
	// sortKey is the primary ascending sort key within tier (quantized to seconds).
	sortKey int64
	// laxitySec is the remaining slack in seconds for 5h-capped accounts.
	laxitySec int64
	// weekly is the observation the account was ranked by; zero when unknown.
	weekly quotasvc.WindowInput
	// session is the current 5-hour observation when the account is 5h-capped.
	session    quotasvc.WindowInput
	hasSession bool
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

func cappedLaxitySec(file cpaauthfiles.File, weekly quotasvc.WindowInput, now int64) int64 {
	if weekly.CycleEndMS == nil || weekly.UsedPercent == nil {
		return math.MaxInt64
	}
	remPct := math.Max(0, 100.0-*weekly.UsedPercent)
	requiredMS := int64(math.Round((remPct / claudePctPerFiveHour(file)) * float64(fiveHourWindowMS)))
	return (*weekly.CycleEndMS - now - requiredMS) / 1000
}

func maxFlushWindowMS(weekly quotasvc.WindowInput) int64 {
	if weekly.UsedPercent == nil {
		return maxFlushMinWindowMS
	}
	remPct := math.Max(0, 100.0-*weekly.UsedPercent)
	windowMS := int64(math.Round(remPct * float64(maxFlushMSPerPercent)))
	if windowMS < maxFlushMinWindowMS {
		return maxFlushMinWindowMS
	}
	return windowMS
}

func classifyClaudeAccount(file cpaauthfiles.File, weekly quotasvc.WindowInput, session quotasvc.WindowInput, hasSession bool, now int64) (quotaTier, int64, int64) {
	weeklyReset := resetSortKey(weekly)
	if *weekly.UsedPercent >= 100 {
		return tierWeeklyExhausted, weeklyReset, math.MaxInt64
	}
	if hasSession {
		sessionReset := resetSortKey(session)
		if session.UsedPercent != nil && *session.UsedPercent >= 100 {
			return tierSessionExhausted, sessionReset, math.MaxInt64
		}
		laxity := cappedLaxitySec(file, weekly, now)
		if laxity <= cappedCriticalLaxitySec {
			return tierCappedCritical, laxity, laxity
		}
		if session.CycleEndMS != nil && session.UsedPercent != nil && *session.UsedPercent > 0 && *session.CycleEndMS-now <= activeFiveHourFinishWindowMS {
			return tierCappedActiveFinish, sessionReset, laxity
		}
		return tierCappedNormal, laxity, laxity
	}
	if weekly.CycleEndMS != nil && *weekly.CycleEndMS-now <= maxFlushWindowMS(weekly) {
		return tierUncappedFlush, weeklyReset, math.MaxInt64
	}
	return tierUncappedNormal, weeklyReset, math.MaxInt64
}

func routingTierLabel(tier quotaTier) string {
	switch tier {
	case tierCappedCritical:
		return "5h critical"
	case tierUncappedFlush:
		return "max flush"
	case tierCappedActiveFinish:
		return "5h active"
	case tierCappedNormal:
		return "5h capped"
	case tierUncappedNormal:
		return "max overflow"
	case tierSessionExhausted:
		return "5h full"
	case tierWeeklyExhausted:
		return "weekly full"
	default:
		return ""
	}
}

// planResetPriorities ranks enabled Claude credentials using a two-class
// laxity + Max flush policy:
//  1. Critical 5h-capped accounts (<= 24h slack) by lowest laxity first.
//  2. Uncapped Max accounts inside their end-of-cycle flush window by earliest reset.
//  3. Active 5h-capped accounts whose partial 5h window expires within 2h.
//  4. Normal 5h-capped accounts by lowest laxity first (so 5h clocks stay busy
//     before touching uncapped Max capacity).
//  5. Uncapped Max accounts outside their flush window by earliest reset (burst overflow).
//  6. 5h-exhausted accounts by earliest 5h reset.
//  7. Accounts with unknown weekly quota in their current priority order.
//  8. Weekly-exhausted accounts by earliest weekly reset.
//
// A manual pin goes first unless its weekly or 5-hour limit is known to be exhausted.
func planResetPriorities(files []cpaauthfiles.File, windows map[string]quotasvc.WindowInput, sessions map[string]quotasvc.WindowInput, now int64, pinned string) ([]resetPriority, error) {
	ranked := []resetPriority{}
	known := 0
	for _, file := range files {
		if !strings.EqualFold(file.Provider, "claude") || file.Disabled {
			continue
		}
		item := resetPriority{file: file, tier: tierUnknown, laxitySec: math.MaxInt64}
		if q, ok := currentWeekly(windows, file.AuthIndex, now); ok {
			s, hasSession := currentSession(sessions, file.AuthIndex, now)
			item.weekly = q
			item.session = s
			item.hasSession = hasSession
			item.tier, item.sortKey, item.laxitySec = classifyClaudeAccount(file, q, s, hasSession, now)
			known++
		}
		ranked = append(ranked, item)
	}
	if known == 0 && len(ranked) > 0 && pinned == "" {
		return nil, errNoWeeklyQuotas
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.tier == tierUnknown {
			pa, _ := currentPriority(a.file)
			pb, _ := currentPriority(b.file)
			if pa != pb {
				return pa > pb
			}
		} else {
			if a.sortKey != b.sortKey {
				return a.sortKey < b.sortKey
			}
			if a.laxitySec != b.laxitySec {
				return a.laxitySec < b.laxitySec
			}
			if ka, kb := resetSortKey(a.weekly), resetSortKey(b.weekly); ka != kb {
				return ka < kb
			}
		}
		return a.file.Name < b.file.Name
	})
	ranked = pinFirst(ranked, func(item resetPriority) bool {
		return pinned != "" && item.file.AuthIndex == pinned && item.tier != tierWeeklyExhausted && item.tier != tierSessionExhausted
	})
	for i := range ranked {
		ranked[i].priority = (len(ranked) - i) * 10
	}
	return ranked, nil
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
	for _, item := range plan {
		failure := w.retries[item.file.AuthIndex]
		orderKey := item.sortKey
		if item.tier == tierUnknown {
			orderKey = 0
		}
		order = append(order, RoutingAccount{
			Name: item.file.Name, AuthIndex: item.file.AuthIndex, Priority: item.priority,
			Tier: routingTierLabel(item.tier), CycleEndMS: item.weekly.CycleEndMS, UsedPercent: item.weekly.UsedPercent,
			Pinned: item.file.AuthIndex == pinned, QuotaUnknown: item.tier == tierUnknown,
			Plan: w.plans[item.file.AuthIndex].Plan, QuotaError: failure.Error, QuotaErrorStatus: failure.Status,
			orderChecked: true, orderTier: int(item.tier), orderKey: orderKey,
		})
	}
	updateRoutingStatus("claude", func(status *RoutingStatus) {
		status.Order = order
		status.Warning = warning
		status.LastAppliedAtMS = now
	})
	for _, item := range plan {
		if current, ok := currentPriority(item.file); ok && current == item.priority {
			continue
		}
		if err := patchAuthFilePriority(ctx, w.client, setup, item.file, item.priority); err != nil {
			return fmt.Errorf("reset priority: %w", err)
		}
		log.Printf("[claude-reset-priority] updated %s to %d", item.file.Name, item.priority)
	}
	return planErr
}
