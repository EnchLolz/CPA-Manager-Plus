package worker

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	quotasvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
)

func planOrder(t *testing.T, files []cpaauthfiles.File, windows map[string]quotasvc.WindowInput, now int64, pinned string) []string {
	t.Helper()
	return planOrderWithSessions(t, files, windows, nil, now, pinned)
}

func planOrderWithSessions(t *testing.T, files []cpaauthfiles.File, windows map[string]quotasvc.WindowInput, sessions map[string]quotasvc.WindowInput, now int64, pinned string) []string {
	t.Helper()
	plan, err := planResetPriorities(files, windows, sessions, now, pinned)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	order := []string{}
	for i, item := range plan {
		if item.priority != (len(plan)-i)*10 {
			t.Fatalf("position %d has priority %d", i, item.priority)
		}
		order = append(order, item.file.AuthIndex)
	}
	return order
}

func assertOrder(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v, want %v", got, want)
		}
	}
}

func TestResetPriorityRolloverAndExhaustion(t *testing.T) {
	const now int64 = 10000000
	a, b := now+100000, now+200000
	usedA, usedB := 20.0, 40.0
	files := []cpaauthfiles.File{{Name: "max", AuthIndex: "a", Provider: "claude"}, {Name: "team", AuthIndex: "b", Provider: "claude"}, {Name: "disabled", Provider: "claude", Disabled: true}, {Name: "codex", Provider: "codex"}}
	windows := map[string]quotasvc.WindowInput{"a": {CycleEndMS: &a, ObservedAtMS: now, UsedPercent: &usedA}, "b": {CycleEndMS: &b, ObservedAtMS: now, UsedPercent: &usedB}}
	assertOrder(t, planOrder(t, files, windows, now, ""), "a", "b")
	a += 604800000
	assertOrder(t, planOrder(t, files, windows, now, ""), "b", "a")
	usedB = 100
	assertOrder(t, planOrder(t, files, windows, now, ""), "a", "b")
	// An unknown quota ranks above a known exhausted one, never above quota left.
	delete(windows, "a")
	assertOrder(t, planOrder(t, files, windows, now, ""), "a", "b")
	delete(windows, "b")
	if _, err := planResetPriorities(files, windows, nil, now, ""); !errors.Is(err, errNoWeeklyQuotas) {
		t.Fatalf("ordering without any quota: %v", err)
	}
}

func TestResetPriorityIgnoresEndedOrOldObservations(t *testing.T) {
	now := int64(10_000_000_000)
	end := now - 1
	used := 20.0
	files := []cpaauthfiles.File{{Provider: "claude", AuthIndex: "a"}}
	windows := map[string]quotasvc.WindowInput{"a": {CycleEndMS: &end, ObservedAtMS: now, UsedPercent: &used}}
	if _, err := planResetPriorities(files, windows, nil, now, ""); err == nil {
		t.Fatal("past reset accepted")
	}
	end = now + 10000
	// A weekly reset stays valid through ordinary quota backoff.
	windows["a"] = quotasvc.WindowInput{CycleEndMS: &end, ObservedAtMS: now - time.Hour.Milliseconds(), UsedPercent: &used}
	if _, err := planResetPriorities(files, windows, nil, now, ""); err != nil {
		t.Fatalf("hour-old observation rejected: %v", err)
	}
	windows["a"] = quotasvc.WindowInput{CycleEndMS: &end, ObservedAtMS: now - routingQuotaMaxAge.Milliseconds() - 1, UsedPercent: &used}
	if _, err := planResetPriorities(files, windows, nil, now, ""); err == nil {
		t.Fatal("observation older than the routing limit accepted")
	}
}

// Replays Kiwi on 2026-11-05: jdoe88389's sign-in expired on Nov 2, which froze
// the whole order and left nathanqye first right after its weekly reset.
func TestResetPriorityRanksPastAnUnreadableAccount(t *testing.T) {
	now := time.Date(2026, 11, 5, 18, 50, 0, 0, time.UTC)
	hours := func(h float64) *int64 {
		v := now.Add(time.Duration(h * float64(time.Hour))).UnixMilli()
		return &v
	}
	pct := func(v float64) *float64 { return &v }
	priority := func(p string) map[string]any { return map[string]any{"priority": json.Number(p)} }
	files := []cpaauthfiles.File{
		{Name: "claude-0db9a0c2-nathanqye.json", AuthIndex: "nathanqye", Provider: "claude", Raw: priority("50")},
		{Name: "claude-3c53bcdc-pineapple.json", AuthIndex: "max-pineapple", Provider: "claude", Raw: priority("40")},
		{Name: "claude-52aa2655-pineapple.json", AuthIndex: "team-pineapple", Provider: "claude", Raw: priority("30")},
		{Name: "claude-52aa2655-jdoe88389.json", AuthIndex: "jdoe", Provider: "claude", Raw: priority("20")},
		{Name: "claude-52aa2655-enchlolzpro.json", AuthIndex: "enchlolzpro", Provider: "claude", Raw: priority("10")},
		{Name: "claude-cmu.json", AuthIndex: "cmu", Provider: "claude", Disabled: true},
	}
	observed := now.UnixMilli()
	windows := map[string]quotasvc.WindowInput{
		"nathanqye":      {CycleEndMS: hours(167), ObservedAtMS: observed, UsedPercent: pct(3)},
		"max-pineapple":  {CycleEndMS: hours(1.2), ObservedAtMS: observed, UsedPercent: pct(37)},
		"team-pineapple": {CycleEndMS: hours(12), ObservedAtMS: observed, UsedPercent: pct(7)},
		"enchlolzpro":    {CycleEndMS: hours(148), ObservedAtMS: observed, UsedPercent: pct(0)},
		// Last read three days ago, before its sign-in expired.
		"jdoe": {CycleEndMS: hours(64), ObservedAtMS: now.Add(-74 * time.Hour).UnixMilli(), UsedPercent: pct(26)},
	}
	unixMS := now.UnixMilli()
	assertOrder(t, planOrder(t, files, windows, unixMS, ""), "max-pineapple", "team-pineapple", "enchlolzpro", "nathanqye", "jdoe")
	assertOrder(t, planOrder(t, files, windows, unixMS, "nathanqye"), "nathanqye", "max-pineapple", "team-pineapple", "enchlolzpro", "jdoe")
	// A pin on the unreadable account is still honored; nothing says it is exhausted.
	assertOrder(t, planOrder(t, files, windows, unixMS, "jdoe"), "jdoe", "max-pineapple", "team-pineapple", "enchlolzpro", "nathanqye")

	plan, _ := planResetPriorities(files, windows, nil, unixMS, "")
	if warning, paused := routingWarning(plan); paused || warning != "1 account has no current weekly quota and is ranked after accounts with quota left" {
		t.Fatalf("warning %q paused %v", warning, paused)
	}
}

func TestResetPriorityIdleAndUnknownAccounts(t *testing.T) {
	const now int64 = 10_000_000_000
	end := now + 3_600_000
	used, idle := 50.0, 0.0
	files := []cpaauthfiles.File{
		{Name: "unknown-low", AuthIndex: "u1", Provider: "claude", Raw: map[string]any{"priority": json.Number("10")}},
		{Name: "idle", AuthIndex: "idle", Provider: "claude"},
		{Name: "unknown-high", AuthIndex: "u2", Provider: "claude", Raw: map[string]any{"priority": json.Number("90")}},
		{Name: "running", AuthIndex: "running", Provider: "claude"},
	}
	windows := map[string]quotasvc.WindowInput{
		"running": {CycleEndMS: &end, ObservedAtMS: now, UsedPercent: &used},
		// An unused account has no weekly cycle yet; it would reset last.
		"idle": {ObservedAtMS: now, UsedPercent: &idle},
	}
	// Unknown accounts keep their current relative order behind known ones.
	assertOrder(t, planOrder(t, files, windows, now, ""), "running", "idle", "u2", "u1")
}

func TestResetPriorityWithoutQuotasMovesOnlyThePin(t *testing.T) {
	files := []cpaauthfiles.File{
		{Name: "a", AuthIndex: "a", Provider: "claude", Raw: map[string]any{"priority": json.Number("50")}},
		{Name: "b", AuthIndex: "b", Provider: "claude", Raw: map[string]any{"priority": json.Number("40")}},
		{Name: "c", AuthIndex: "c", Provider: "claude", Raw: map[string]any{"priority": json.Number("30")}},
		{Name: "off", AuthIndex: "off", Provider: "claude", Disabled: true, Raw: map[string]any{"priority": json.Number("90")}},
		{Name: "codex", AuthIndex: "x", Provider: "codex", Raw: map[string]any{"priority": json.Number("99")}},
	}
	assertOrder(t, planOrder(t, files, nil, 1, "c"), "c", "a", "b")
	plan, _ := planResetPriorities(files, nil, nil, 1, "c")
	if _, paused := routingWarning(plan); !paused {
		t.Fatal("an order without quotas must be reported as paused")
	}
}

func TestResetPriorityTwoClassLaxityAndMaxFlush(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 15, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	hours := func(h float64) *int64 {
		v := now.Add(time.Duration(h * float64(time.Hour))).UnixMilli()
		return &v
	}
	pct := func(v float64) *float64 { return &v }
	meta := func(orgType, tier string) map[string]any {
		return map[string]any{"organization_type": orgType, "rate_limit_tier": tier}
	}

	files := []cpaauthfiles.File{
		{Name: "claude-jdoe.json", AuthIndex: "jdoe", Provider: "claude", Raw: meta("claude_team", "default_claude_max_5x")},
		{Name: "claude-ench.json", AuthIndex: "ench", Provider: "claude", Raw: meta("claude_team", "default_claude_max_5x")},
		{Name: "claude-andrew.json", AuthIndex: "andrew", Provider: "claude", Raw: meta("claude_pro", "default_claude_ai")},
		{Name: "claude-team-pine.json", AuthIndex: "team-pine", Provider: "claude", Raw: meta("claude_team", "default_claude_max_5x")},
		{Name: "claude-max-nathan.json", AuthIndex: "max-nathan", Provider: "claude", Raw: meta("claude_max", "default_claude_max_20x")},
		{Name: "claude-max-pine.json", AuthIndex: "max-pine", Provider: "claude", Raw: meta("claude_max", "default_claude_max_20x")},
	}

	weekly := map[string]quotasvc.WindowInput{
		"jdoe":       {CycleEndMS: hours(46.8), ObservedAtMS: nowMS, UsedPercent: pct(0)},
		"ench":       {CycleEndMS: hours(130.8), ObservedAtMS: nowMS, UsedPercent: pct(0)},
		"andrew":     {CycleEndMS: hours(156.8), ObservedAtMS: nowMS, UsedPercent: pct(15)},
		"team-pine":  {CycleEndMS: hours(162.8), ObservedAtMS: nowMS, UsedPercent: pct(16)},
		"max-nathan": {CycleEndMS: hours(149.8), ObservedAtMS: nowMS, UsedPercent: pct(36)},
		"max-pine":   {CycleEndMS: hours(151.8), ObservedAtMS: nowMS, UsedPercent: pct(63)},
	}
	sessions := map[string]quotasvc.WindowInput{
		"jdoe":      {ObservedAtMS: nowMS, UsedPercent: pct(0)},
		"ench":      {ObservedAtMS: nowMS, UsedPercent: pct(0)},
		"andrew":    {ObservedAtMS: nowMS, UsedPercent: pct(0)},
		"team-pine": {ObservedAtMS: nowMS, UsedPercent: pct(0)},
	}

	// Normal regime: all 5h-capped accounts outrank both Max accounts even when
	// Max resets earlier than andrew and team-pine; jdoe is critical (laxity ~17h).
	assertOrder(t, planOrderWithSessions(t, files, weekly, sessions, nowMS, ""),
		"jdoe", "ench", "andrew", "team-pine", "max-nathan", "max-pine")

	// When a 5h-capped account hits 100% 5h, it drops below active Max accounts
	// and a manual pin on it is bypassed until its 5h window resets.
	sessions["andrew"] = quotasvc.WindowInput{CycleEndMS: hours(0.4), ObservedAtMS: nowMS, UsedPercent: pct(100)}
	assertOrder(t, planOrderWithSessions(t, files, weekly, sessions, nowMS, ""),
		"jdoe", "ench", "team-pine", "max-nathan", "max-pine", "andrew")
	assertOrder(t, planOrderWithSessions(t, files, weekly, sessions, nowMS, "andrew"),
		"jdoe", "ench", "team-pine", "max-nathan", "max-pine", "andrew")

	// Once its 5h reset timestamp passes (even before the next poll), it stays
	// classified as 5h-capped with an idle window and returns above Max.
	sessions["andrew"] = quotasvc.WindowInput{CycleEndMS: hours(-0.1), ObservedAtMS: nowMS, UsedPercent: pct(100)}
	assertOrder(t, planOrderWithSessions(t, files, weekly, sessions, nowMS, ""),
		"jdoe", "ench", "andrew", "team-pine", "max-nathan", "max-pine")

	// Active partial 5h window expiring within 2h finishes before opening idle
	// normal 5h-capped accounts, without preempting critical 5h-capped accounts.
	sessions["team-pine"] = quotasvc.WindowInput{CycleEndMS: hours(1.5), ObservedAtMS: nowMS, UsedPercent: pct(45)}
	assertOrder(t, planOrderWithSessions(t, files, weekly, sessions, nowMS, ""),
		"jdoe", "team-pine", "ench", "andrew", "max-nathan", "max-pine")
	sessions["team-pine"] = quotasvc.WindowInput{ObservedAtMS: nowMS, UsedPercent: pct(0)}

	// Max flush guardrail: when max-nathan enters its flush window (64% rem -> 21.3h),
	// it promotes above non-critical 5h-capped accounts while staying below critical jdoe.
	weekly["max-nathan"] = quotasvc.WindowInput{CycleEndMS: hours(20), ObservedAtMS: nowMS, UsedPercent: pct(36)}
	assertOrder(t, planOrderWithSessions(t, files, weekly, sessions, nowMS, ""),
		"jdoe", "max-nathan", "ench", "andrew", "team-pine", "max-pine")

	// Pro gets a head start over Team at the same reset date & remaining %
	// because Pro burns less weekly % per 5h window (13.5% vs 16.7%).
	sameEnd := hours(100)
	weekly["andrew"] = quotasvc.WindowInput{CycleEndMS: sameEnd, ObservedAtMS: nowMS, UsedPercent: pct(0)}
	weekly["ench"] = quotasvc.WindowInput{CycleEndMS: sameEnd, ObservedAtMS: nowMS, UsedPercent: pct(0)}
	weekly["max-nathan"] = quotasvc.WindowInput{CycleEndMS: hours(149.8), ObservedAtMS: nowMS, UsedPercent: pct(36)}
	assertOrder(t, planOrderWithSessions(t, files, weekly, sessions, nowMS, ""),
		"jdoe", "andrew", "ench", "team-pine", "max-nathan", "max-pine")
}

func TestResetPriorityMultiTierHealthIsInOrder(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 15, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	hours := func(h float64) *int64 {
		v := now.Add(time.Duration(h * float64(time.Hour))).UnixMilli()
		return &v
	}
	pct := func(v float64) *float64 { return &v }
	files := []cpaauthfiles.File{
		{Name: "team-late.json", AuthIndex: "team", Provider: "claude"},
		{Name: "max-early.json", AuthIndex: "max", Provider: "claude"},
	}
	weekly := map[string]quotasvc.WindowInput{
		"team": {CycleEndMS: hours(160), ObservedAtMS: nowMS, UsedPercent: pct(10)},
		"max":  {CycleEndMS: hours(140), ObservedAtMS: nowMS, UsedPercent: pct(30)},
	}
	sessions := map[string]quotasvc.WindowInput{
		"team": {ObservedAtMS: nowMS, UsedPercent: pct(0)},
	}
	plan, err := planResetPriorities(files, weekly, sessions, nowMS, "")
	if err != nil {
		t.Fatal(err)
	}
	order := make([]RoutingAccount, 0, len(plan))
	for _, item := range plan {
		order = append(order, RoutingAccount{
			Name: item.file.Name, AuthIndex: item.file.AuthIndex, Priority: item.priority,
			Tier: routingTierLabel(item.tier), CycleEndMS: item.weekly.CycleEndMS, UsedPercent: item.weekly.UsedPercent,
			orderChecked: true, orderTier: int(item.tier), orderKey: item.sortKey,
		})
	}
	// Team resets later than Max (160h vs 140h) yet legitimately ranks first;
	// routing health must treat this as in-order.
	if h := summarizeRouting(RoutingStatus{Enabled: true, Order: order}); h.OutOfOrder {
		t.Fatalf("two-class order falsely flagged out_of_order: %+v", h)
	}
}
