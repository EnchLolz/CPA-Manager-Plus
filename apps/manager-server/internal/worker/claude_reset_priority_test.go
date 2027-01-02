package worker

import (
	"encoding/json"
	"errors"
	"strconv"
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
		if i > 0 && item.priority >= plan[i-1].priority && (item.tier != tierReady || item.priority > plan[i-1].priority) {
			t.Fatalf("position %d has priority %d after %d", i, item.priority, plan[i-1].priority)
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
	assertOrder(t, planOrder(t, files, windows, unixMS, ""), "max-pineapple", "team-pineapple", "nathanqye", "enchlolzpro", "jdoe")
	assertOrder(t, planOrder(t, files, windows, unixMS, "nathanqye"), "nathanqye", "max-pineapple", "team-pineapple", "enchlolzpro", "jdoe")
	// A pin on the unreadable account is still honored; nothing says it is exhausted.
	assertOrder(t, planOrder(t, files, windows, unixMS, "jdoe"), "jdoe", "max-pineapple", "team-pineapple", "nathanqye", "enchlolzpro")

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

type claudeFixture struct {
	files            []cpaauthfiles.File
	weekly, sessions map[string]quotasvc.WindowInput
	now              time.Time
}

// kiwiFixture is Kiwi on 2027-01-02, when a fixed order sent every session to
// jdoe while five accounts sat at 100%.
func kiwiFixture() claudeFixture {
	f := claudeFixture{now: time.Date(2027, 1, 2, 11, 24, 0, 0, time.UTC), weekly: map[string]quotasvc.WindowInput{}, sessions: map[string]quotasvc.WindowInput{}}
	for _, a := range []struct {
		name, org, tier   string
		used, reset       float64
		fiveUsed, fiveEnd float64
	}{
		{"jdoe", "claude_team", "default_claude_max_5x", 5, 23.6, 3, 1.77},
		{"ench", "claude_team", "default_claude_max_5x", 0, 107, 0, 0},
		{"andrew", "claude_pro", "default_claude_ai", 0, 133, 0, 0},
		{"team-pine", "claude_team", "default_claude_max_5x", 0, 139, 0, 0},
		{"max-nathan", "claude_max", "default_claude_max_20x", 0, 126, -1, 0},
		{"max-pine", "claude_max", "default_claude_max_20x", 0, 128, -1, 0},
	} {
		f.files = append(f.files, cpaauthfiles.File{Name: "claude-" + a.name + ".json", AuthIndex: a.name, Provider: "claude",
			Raw: map[string]any{"organization_type": a.org, "rate_limit_tier": a.tier}})
		f.set(f.weekly, a.name, a.used, a.reset)
		if a.fiveUsed >= 0 {
			f.set(f.sessions, a.name, a.fiveUsed, a.fiveEnd)
		}
	}
	return f
}

// set records a window; zero hours means it has not started.
func (f claudeFixture) set(windows map[string]quotasvc.WindowInput, name string, used, hours float64) {
	q := quotasvc.WindowInput{ObservedAtMS: f.now.UnixMilli(), UsedPercent: &used}
	if hours != 0 {
		end := f.now.Add(time.Duration(hours * float64(time.Hour))).UnixMilli()
		q.CycleEndMS = &end
	}
	windows[name] = q
}

func (f claudeFixture) plan(t *testing.T, pinned string) map[string]resetPriority {
	t.Helper()
	plan, err := planResetPriorities(f.files, f.weekly, f.sessions, f.now.UnixMilli(), pinned)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]resetPriority{}
	for _, item := range plan {
		out[item.file.AuthIndex] = item
	}
	return out
}

func (f claudeFixture) apply(plan map[string]resetPriority) {
	for _, file := range f.files {
		file.Raw["weight"] = json.Number(strconv.Itoa(plan[file.AuthIndex].weight))
	}
}

func TestClaudeAccountsShareTrafficByPace(t *testing.T) {
	f := kiwiFixture()
	plan := f.plan(t, "")
	total := 0
	for name, item := range plan {
		if item.priority != 10 || item.weight < 1 {
			t.Fatalf("%s is not in the pool: priority %d weight %d", name, item.priority, item.weight)
		}
		total += item.weight
	}
	if total < 97 || total > 103 {
		t.Fatalf("weights add up to %d", total)
	}
	// jdoe's quota expires within a day, so it leads without taking everything.
	if w := plan["jdoe"].weight; w < 35 || w > 50 {
		t.Fatalf("jdoe gets %d%%", w)
	}
	// Otherwise the bigger plans carry more.
	if !(plan["max-nathan"].weight > plan["ench"].weight && plan["ench"].weight > plan["andrew"].weight) {
		t.Fatalf("shares do not follow plan size: %+v", plan)
	}

	// A nearly spent 5-hour window takes traffic off an account before it is full.
	f.set(f.sessions, "jdoe", 97, 1.77)
	if w := f.plan(t, "")["jdoe"].weight; w > 10 {
		t.Fatalf("jdoe still gets %d%% with 3%% of its 5-hour window left", w)
	}
	// A Max account about to reset with quota left is used up first.
	f.set(f.weekly, "max-pine", 40, 3)
	if w := f.plan(t, "")["max-pine"].weight; w < 80 {
		t.Fatalf("expiring Max quota gets only %d%%", w)
	}
}

func TestClaudeExhaustedAccountsLeaveThePool(t *testing.T) {
	f := kiwiFixture()
	f.set(f.sessions, "andrew", 100, 0.4)
	f.set(f.weekly, "ench", 100, 50)
	delete(f.weekly, "team-pine")
	plan := f.plan(t, "")
	if plan["jdoe"].priority != 40 || plan["max-pine"].priority != 40 || plan["andrew"].priority != 30 || plan["team-pine"].priority != 20 || plan["ench"].priority != 10 {
		t.Fatalf("unexpected priorities %+v", plan)
	}
	// A pin on an exhausted account waits; on a usable one it goes ahead alone.
	if pinned := f.plan(t, "andrew"); pinned["andrew"].priority != 30 {
		t.Fatalf("exhausted pin has priority %d", pinned["andrew"].priority)
	}
	if pinned := f.plan(t, "max-pine"); pinned["max-pine"].priority != 50 || pinned["jdoe"].priority != 40 {
		t.Fatalf("pin is not alone at the top: %+v", pinned)
	}
	// An ended 5-hour window puts the account back before the next reading.
	f.set(f.sessions, "andrew", 100, -0.1)
	if back := f.plan(t, ""); back["andrew"].priority != back["jdoe"].priority {
		t.Fatalf("andrew did not return: %+v", back["andrew"])
	}
}

// CPA restarts its rotation whenever a weight changes, so ordinary movement
// between polls must not touch them.
func TestClaudeWeightsAreStableBetweenPolls(t *testing.T) {
	f := kiwiFixture()
	before := f.plan(t, "")
	f.apply(before)
	f.set(f.weekly, "jdoe", 8, 22.8)
	f.set(f.weekly, "max-nathan", 2, 125)
	for name, item := range f.plan(t, "") {
		if item.weight != before[name].weight {
			t.Fatalf("%s moved from %d to %d", name, before[name].weight, item.weight)
		}
	}
	f.set(f.weekly, "jdoe", 80, 15)
	if after := f.plan(t, ""); after["jdoe"].weight >= before["jdoe"].weight/2 {
		t.Fatalf("jdoe kept %d%% with its quota mostly spent", after["jdoe"].weight)
	}
}

func TestBalancedPoolHealthIsInOrder(t *testing.T) {
	f := kiwiFixture()
	plan, err := planResetPriorities(f.files, f.weekly, f.sessions, f.now.UnixMilli(), "")
	if err != nil {
		t.Fatal(err)
	}
	shares := poolShares(plan)
	order := []RoutingAccount{}
	for i, item := range plan {
		order = append(order, RoutingAccount{Priority: item.priority, Share: shares[i], orderChecked: true, orderTier: int(item.tier), orderKey: item.sortKey})
	}
	if h := summarizeRouting(RoutingStatus{Enabled: true, Order: order}); h.OutOfOrder {
		t.Fatalf("balanced accounts flagged out of order: %+v", order)
	}
	order[1].Share = 0
	if h := summarizeRouting(RoutingStatus{Enabled: true, Order: order}); !h.OutOfOrder {
		t.Fatal("missed two unbalanced accounts at one priority")
	}
}
