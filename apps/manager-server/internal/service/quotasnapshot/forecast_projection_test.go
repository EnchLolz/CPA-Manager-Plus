package quotasnapshot

import (
	"context"
	"fmt"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

const projectionTestBase = quotaLifecycleBaseMS
const projectionTestHour = quotaLifecycleHourMS

func writeProjectionObservation(t *testing.T, service *Service, account QueryAccount, id, kind, scope, source, accuracy string, at, start, duration int64, used *float64) {
	t.Helper()
	end := start + duration*1000
	window := WindowInput{
		ProviderWindowID: id, WindowKind: kind, WindowMode: "fixed", ModelScopeKind: "all", Source: source,
		SourceObservationID: fmt.Sprintf("projection-%d-%v", at, used), ObservedAtMS: at,
		BoundaryAccuracy: accuracy, UsedPercent: used,
	}
	if scope != "" {
		window.ModelScopeKind, window.ModelScopeKey = "family", scope
	}
	if start != 0 {
		window.CycleStartMS, window.CycleEndMS, window.DurationSeconds = &start, &end, &duration
	}
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: account.Provider, Account: account.Account, Windows: []WindowInput{window},
	}}}); err != nil {
		t.Fatalf("write quota at %d: %v", at, err)
	}
}

func queryProjection(t *testing.T, s *Service, account QueryAccount, now int64, id string) Window {
	t.Helper()
	res, err := s.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{account}, NowMS: now})
	if err != nil || len(res.Items) != 1 {
		t.Fatalf("query quota: %+v, %v", res, err)
	}
	for _, window := range res.Items[0].Windows {
		if window.ProviderWindowID == id {
			return window
		}
	}
	t.Fatalf("window %q not found: %+v", id, res.Items[0].Windows)
	return Window{}
}

func projectionTestAccount(provider string) QueryAccount {
	return QueryAccount{RowKey: provider, Provider: provider, Account: AccountTarget{
		AuthFileSnapshot: provider + "-forecast.json", AuthProviderSnapshot: provider,
		AuthIndex: "forecast-" + provider, AccountSnapshot: "forecast@example.com",
	}}
}

func TestQuotaProjectionPHXRefillSurvivesCorrectionAndMultipleRefills(t *testing.T) {
	const duration = int64(5 * 60 * 60)
	const end = projectionTestBase + duration*1000
	const id = "five-hour"
	s := newQuotaSnapshotTestService(t, end+projectionTestHour)
	a := projectionTestAccount("claude")
	baselineAt := projectionTestBase + 2*projectionTestHour
	for i, used := range []float64{68.2834, 0.4091, 19.95, 19.8467, 21.1079} {
		at := projectionTestBase + projectionTestHour + int64(i)*projectionTestHour/2
		if i == 1 {
			baselineAt = at
		}
		start := projectionTestBase
		source := "response_header"
		if i == 2 {
			start += 350 // same period: API exposes the milliseconds omitted by headers
			source = "api_query"
		}
		writeProjectionObservation(t, s, a, id, "five_hour", "", source, "derived", at, start, duration, &used)
		w := queryProjection(t, s, a, at, id)
		if i == 0 {
			if seg := w.ForecastSegment; seg == nil || seg.TransitionKind != "scheduled" || !seg.Eligible || seg.BaselineUsedPercent != 0 || seg.BaselineObservedAtMS != projectionTestBase {
				t.Fatalf("scheduled P0: %+v", seg)
			}
			continue
		}
		c, f := w.AccountingCycle, w.ForecastSegment
		if c == nil || !c.Complete || c.StartMS != projectionTestBase || c.RefillCount != 1 || c.LastRefillAtMS == nil || *c.LastRefillAtMS != baselineAt || c.PreviousStartMS != nil {
			t.Fatalf("sample %d accounting: %+v", i, c)
		}
		if f == nil || f.TransitionKind != "quota_refill" || f.StartMS != baselineAt || f.BaselineObservedAtMS != baselineAt || f.BaselineUsedPercent != 0.4091 || f.ObservedAtMS != at || f.UsedPercent != used || f.Eligible != (i >= 2) {
			t.Fatalf("sample %d forecast: %+v", i, f)
		}
		if w.PreviousCycle == nil || w.PreviousCycle.EndReason != "early_reset" {
			t.Fatalf("legacy reset split was not preserved: %+v", w.PreviousCycle)
		}
	}
	secondRefillAt := projectionTestBase + 7*projectionTestHour/2
	writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", secondRefillAt, projectionTestBase, duration, float64Pointer(10))
	writeProjectionObservation(t, s, a, id, "five_hour", "", "response_header", "derived", secondRefillAt+1000, projectionTestBase, duration, float64Pointer(10.9))
	w := queryProjection(t, s, a, secondRefillAt+1000, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || c.RefillCount != 2 || f == nil || f.Eligible || f.BaselineObservedAtMS != secondRefillAt || f.BaselineUsedPercent != 10 {
		t.Fatalf("second refill still below 1pp: accounting=%+v forecast=%+v", c, f)
	}
	writeProjectionObservation(t, s, a, id, "five_hour", "", "response_header", "derived", secondRefillAt+2000, projectionTestBase, duration, float64Pointer(11))
	if f := queryProjection(t, s, a, secondRefillAt+2000, id).ForecastSegment; f == nil || !f.Eligible {
		t.Fatalf("second refill reached 1pp: %+v", f)
	}
	writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", end+1000, end, duration, float64Pointer(0.5))
	w = queryProjection(t, s, a, end+1000, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || c.StartMS != end || c.RefillCount != 0 || c.PreviousStartMS != nil || c.PreviousEndMS != nil || f == nil || f.TransitionKind != "scheduled" {
		t.Fatalf("refilled period must not be a prior fallback: accounting=%+v forecast=%+v", c, f)
	}
}

func TestQuotaProjectionAntigravityPartialDropUnknownAndRecovery(t *testing.T) {
	const duration = int64(7 * 24 * 60 * 60)
	const id = "gemini-models:gemini-models-weekly"
	s := newQuotaSnapshotTestService(t, projectionTestBase+7*24*projectionTestHour)
	a := projectionTestAccount("antigravity")
	write := func(hours int64, accuracy string, start int64, used float64) {
		t.Helper()
		writeProjectionObservation(t, s, a, id, "weekly", "gemini", "api_query", accuracy, projectionTestBase+hours*projectionTestHour, start, duration, &used)
	}
	write(8, "exact", projectionTestBase, 15)
	write(16, "exact", projectionTestBase, 9)
	w := queryProjection(t, s, a, projectionTestBase+16*projectionTestHour, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || c.RefillCount != 1 || f == nil || f.Eligible || f.BaselineUsedPercent != 9 {
		t.Fatalf("confirmed partial refill: accounting=%+v forecast=%+v", c, f)
	}
	write(24, "unknown", 0, 2) // rc4 copies active geometry into this persisted row
	w = queryProjection(t, s, a, projectionTestBase+24*projectionTestHour, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || c.Complete || c.RefillCount != 1 || f == nil || f.Eligible || f.TransitionKind != "counter_discontinuity" {
		t.Fatalf("inherited timing must not prove a refill: accounting=%+v forecast=%+v", c, f)
	}
	write(32, "exact", projectionTestBase, 3)
	write(40, "exact", projectionTestBase, 5)
	w = queryProjection(t, s, a, projectionTestBase+40*projectionTestHour, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || !c.Complete || f == nil || !f.Eligible || f.BaselineUsedPercent != 3 || f.BaselineObservedAtMS != projectionTestBase+32*projectionTestHour {
		t.Fatalf("stable timing should restore the continuous accounting range and a fresh segment: accounting=%+v forecast=%+v", c, f)
	}
}

func TestQuotaProjectionCodexHeaderStartJitterAndIdle(t *testing.T) {
	const duration = codexFiveHourSeconds
	const oldEnd = projectionTestBase + duration*1000
	const scheduledStart = oldEnd + 61_155
	const requestAt = scheduledStart - 1155
	s := newQuotaSnapshotTestService(t, scheduledStart+projectionTestHour)
	a := QueryAccount{RowKey: "codex", Provider: "codex", Account: quotaSnapshotTestAccount()}
	writeCodexFiveHourHeader(t, s, projectionTestBase+60_000, projectionTestBase, 80, nil)
	writeCodexInspectionWindows(t, s, oldEnd+30_000, codexInspectionWindow("five-hour", oldEnd+30_000, duration, 0, nil))
	idle := queryProjection(t, s, a, oldEnd+30_000, "five-hour")
	if idle.AccountingCycle != nil || idle.ForecastSegment == nil || idle.ForecastSegment.Eligible || idle.ForecastSegment.TransitionKind != "provisional" {
		t.Fatalf("idle zero is not an anchor: accounting=%+v forecast=%+v", idle.AccountingCycle, idle.ForecastSegment)
	}
	writeCodexFiveHourHeader(t, s, requestAt, scheduledStart, 0, nil)
	writeCodexFiveHourHeader(t, s, requestAt+120_000, scheduledStart, 4, nil)
	w := queryProjection(t, s, a, requestAt+120_000, "five-hour")
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || !c.Complete || c.StartMS != requestAt || c.EndMS != scheduledStart+duration*1000 || f == nil || !f.Eligible || f.TransitionKind != "scheduled" || f.BaselineObservedAtMS != requestAt || f.BaselineUsedPercent != 0 {
		t.Fatalf("trusted Codex request starts 1155ms before scheduled start: accounting=%+v forecast=%+v", c, f)
	}
}

func TestQuotaProjectionConflictingLateObservationAndClockSeparation(t *testing.T) {
	const duration = int64(5 * 60 * 60)
	const id = "five-hour"
	s := newQuotaSnapshotTestService(t, projectionTestBase+4*projectionTestHour)
	a := projectionTestAccount("claude")
	at := projectionTestBase + projectionTestHour
	writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", at, projectionTestBase, duration, float64Pointer(20))
	writeProjectionObservation(t, s, a, id, "five_hour", "", "response_header", "derived", at, projectionTestBase, duration, float64Pointer(3))
	w := queryProjection(t, s, a, at, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || c.Complete || c.RefillCount != 0 || f == nil || f.Eligible || f.UsedPercent != 20 {
		t.Fatalf("same timestamp supplied no chronological drop: accounting=%+v forecast=%+v", c, f)
	}
	writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", at+1000, projectionTestBase, duration, float64Pointer(21))
	writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", at+2000, projectionTestBase, duration, float64Pointer(23))
	writeProjectionObservation(t, s, a, id, "five_hour", "", "response_header", "derived", at+3000, projectionTestBase, duration, nil)
	w = queryProjection(t, s, a, at+3000, id)
	if f := w.ForecastSegment; w.ObservedAtMS != at+3000 || w.FieldSources["quota"].ObservedAtMS != at+2000 || f == nil || !f.Eligible || f.ObservedAtMS != at+2000 || f.BaselineObservedAtMS != at+1000 || f.UsedPercent != 23 {
		t.Fatalf("forecast must follow the selected quota source, not boundary freshness: window=%+v forecast=%+v", w, f)
	}
}

func TestQuotaProjectionPriorRequiresFullContiguousUnrefilledPeriod(t *testing.T) {
	const duration = int64(5 * 60 * 60)
	const id = "five-hour"
	for _, tc := range []struct {
		name     string
		shift    int64
		kind     string
		previous bool
	}{
		{"intact", duration * 1000, "scheduled", true},
		{"early reset", 2 * projectionTestHour, "early_reset", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newQuotaSnapshotTestService(t, projectionTestBase+8*projectionTestHour)
			a := projectionTestAccount("claude")
			writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", projectionTestBase+projectionTestHour, projectionTestBase, duration, float64Pointer(80))
			start := projectionTestBase + tc.shift
			at := start + 1000
			writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", at, start, duration, float64Pointer(1))
			w := queryProjection(t, s, a, at, id)
			c, f := w.AccountingCycle, w.ForecastSegment
			if c == nil || !c.Complete || c.RefillCount != 0 || f == nil || f.TransitionKind != tc.kind || (c.PreviousStartMS != nil) != tc.previous {
				t.Fatalf("accounting=%+v forecast=%+v", c, f)
			}
			if tc.previous && (c.PreviousEndMS == nil || *c.PreviousEndMS != start || *c.PreviousStartMS != projectionTestBase) {
				t.Fatalf("wrong prior bounds: %+v", c)
			}
			if !tc.previous {
				if f.Eligible || f.BaselineUsedPercent != 1 || f.BaselineObservedAtMS != at {
					t.Fatalf("nonzero detection is a baseline, not a forecast: %+v", f)
				}
				writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", at+60000, start, duration, float64Pointer(3))
				f = queryProjection(t, s, a, at+60000, id).ForecastSegment
				if f == nil || !f.Eligible || f.BaselineUsedPercent != 1 || f.UsedPercent != 3 || f.BaselineObservedAtMS != at {
					t.Fatalf("expected two measured percentage points: %+v", f)
				}
			}
		})
	}
}

func TestQuotaProjectionTruncatedCycleChainDoesNotPublishCompleteAccounting(t *testing.T) {
	const duration = int64(5 * 60 * 60)
	const id = "five-hour"
	s := newQuotaSnapshotTestService(t, projectionTestBase+4*projectionTestHour)
	a := projectionTestAccount("claude")
	for i := int64(0); i < 26; i++ {
		at := projectionTestBase + projectionTestHour + i*60_000
		used := 80.0
		if i%2 != 0 {
			used = 0.5
		}
		writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "derived", at, projectionTestBase, duration, &used)
	}
	w := queryProjection(t, s, a, projectionTestBase+projectionTestHour+25*60_000, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || c.Complete || c.PreviousStartMS != nil || f == nil || f.Eligible {
		t.Fatalf("truncated chain must not grant fallback or use the last drop alone: accounting=%+v forecast=%+v", c, f)
	}
}

func TestQuotaProjectionBusyClaudeWeek(t *testing.T) {
	const duration = int64(7 * 24 * 3600)
	s := newQuotaSnapshotTestService(t, projectionTestBase+duration*1000)
	a := projectionTestAccount("claude")
	for i := int64(1); i <= 1025; i++ {
		writeProjectionObservation(t, s, a, "seven-day", "weekly", "", "response_header", "derived", projectionTestBase+i*60000, projectionTestBase, duration, float64Pointer(float64(i)/100))
	}
	w := queryProjection(t, s, a, projectionTestBase+1025*60000, "seven-day")
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || !c.Complete || c.StartMS != projectionTestBase || f == nil || !f.Eligible || f.UsedPercent != 10.25 {
		t.Fatalf("busy week lost its opening evidence: %+v %+v", c, f)
	}
}

func TestQuotaProjectionKeepsFirstRealClaudeReadingAfterLateDrop(t *testing.T) {
	const duration = int64(7 * 24 * 3600)
	s := newQuotaSnapshotTestService(t, projectionTestBase+duration*1000)
	a := projectionTestAccount("claude")
	for _, reading := range []struct{ minute, used int64 }{{1, 30}, {3, 31}, {4, 33}, {2, 10}, {5, 34}} {
		writeProjectionObservation(t, s, a, "seven-day", "weekly", "", "response_header", "derived", projectionTestBase+reading.minute*60000, projectionTestBase, duration, float64Pointer(float64(reading.used)))
		if reading.minute != 2 && reading.minute != 5 {
			continue
		}
		w := queryProjection(t, s, a, projectionTestBase+5*60000, "seven-day")
		c, f := w.AccountingCycle, w.ForecastSegment
		if c == nil || !c.Complete || c.RefillCount != 0 || f == nil || !f.Eligible || f.BaselineUsedPercent != 31 || f.BaselineObservedAtMS != projectionTestBase+3*60000 {
			t.Fatalf("after minute %d: lost post-guard baseline: %+v %+v", reading.minute, c, f)
		}
	}
}

func TestQuotaProjectionAntigravityResetJitterAndNonSharedClaudeJitter(t *testing.T) {
	t.Run("antigravity_1s_jitter_preserves_evidence_and_previous_period", func(t *testing.T) {
		const duration = int64(5 * 3600)
		const id = "gemini-models:gemini-5h"
		start1 := projectionTestBase
		end1 := start1 + duration*1000
		start2 := end1 + 2*projectionTestHour
		end2 := start2 + duration*1000
		s := newQuotaSnapshotTestService(t, end2)
		a := projectionTestAccount("antigravity")

		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", start1+10*60_000, start1, duration, float64Pointer(10))
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", start1+30*60_000, start1+1000, duration, float64Pointer(18))
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", start1+60*60_000, start1+1000, duration, float64Pointer(25.6))

		w1 := queryProjection(t, s, a, start1+60*60_000, id)
		if c, f := w1.AccountingCycle, w1.ForecastSegment; c == nil || !c.Complete || c.RefillCount != 0 ||
			f == nil || !f.Eligible || f.TransitionKind != "scheduled" || f.UsedPercent != 25.6 {
			t.Fatalf("antigravity +1s jitter broke current projection: accounting=%+v forecast=%+v", c, f)
		}

		// Persisted snapshot must preserve its original +1s timing instead of canonicalized cycle bounds.
		var storedStart int64
		if err := s.store.SQLDB().QueryRow(`select cycle_start_ms from account_quota_snapshots where observed_at_ms = ?`, start1+60*60_000).Scan(&storedStart); err != nil || storedStart != start1+1000 {
			t.Fatalf("persisted cycle_start_ms = %d (err=%v), want %d", storedStart, err, start1+1000)
		}

		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", start2+5*60_000, start2, duration, float64Pointer(4))
		w2 := queryProjection(t, s, a, start2+5*60_000, id)
		requireDisplayPeriod(t, w2, start1, end1, start1, end1, "scheduled", "exact", 0)
	})

	t.Run("non_shared_claude_subsecond_jitter_preserves_evidence_and_previous_period", func(t *testing.T) {
		const duration = int64(7 * 24 * 3600)
		const id = "seven-day-sonnet"
		start1 := projectionTestBase
		end1 := start1 + duration*1000
		start2 := end1 + projectionTestHour
		end2 := start2 + duration*1000
		s := newQuotaSnapshotTestService(t, end2)
		a := projectionTestAccount("claude")

		writeProjectionObservation(t, s, a, id, "weekly", "sonnet", "api_query", "exact", start1+projectionTestHour, start1, duration, float64Pointer(12))
		writeProjectionObservation(t, s, a, id, "weekly", "sonnet", "api_query", "exact", start1+2*projectionTestHour, start1+340, duration, float64Pointer(19))

		w1 := queryProjection(t, s, a, start1+2*projectionTestHour, id)
		if c, f := w1.AccountingCycle, w1.ForecastSegment; c == nil || !c.Complete || f == nil || !f.Eligible || f.UsedPercent != 19 {
			t.Fatalf("non-shared claude +340ms jitter broke current projection: accounting=%+v forecast=%+v", c, f)
		}

		writeProjectionObservation(t, s, a, id, "weekly", "sonnet", "api_query", "exact", start2+projectionTestHour, start2, duration, float64Pointer(5))
		w2 := queryProjection(t, s, a, start2+projectionTestHour, id)
		requireDisplayPeriod(t, w2, start1, end1, start1, end1, "scheduled", "exact", 0)
	})
}

func TestQuotaProjectionAntigravityIdleZeroProvisionalAndCycleAnchor(t *testing.T) {
	const duration = int64(5 * 3600)
	const id = "gemini-models:gemini-5h"
	c1Start := projectionTestBase
	c1End := c1Start + duration*1000
	idle1At := c1End + 2*projectionTestHour + 47*60_000
	idle2At := idle1At + 2*60_000
	c2Start := idle1At + 222_000
	c2End := c2Start + duration*1000
	c3Start := c2End
	c3End := c3Start + duration*1000

	s := newQuotaSnapshotTestService(t, c3End)
	a := projectionTestAccount("antigravity")

	// Cycle 1 with real usage.
	writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c1Start+projectionTestHour, c1Start, duration, float64Pointer(17.7))
	writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c1Start+2*projectionTestHour, c1Start, duration, float64Pointer(25.6))

	// First idle 0% poll after Cycle 1 expired closes Cycle 1 as scheduled without opening a fake provisional cycle.
	writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", idle1At, idle1At-1000, duration, float64Pointer(0))
	wIdle := queryProjection(t, s, a, idle1At, id)
	if wIdle.CurrentCycle != nil || wIdle.PreviousCycle == nil || wIdle.PreviousCycle.EndReason != "scheduled" ||
		wIdle.AccountingCycle != nil || wIdle.ForecastSegment == nil || wIdle.ForecastSegment.Eligible || wIdle.ForecastSegment.TransitionKind != "provisional" {
		t.Fatalf("idle antigravity zero should close old cycle and remain provisional: current=%+v prev=%+v accounting=%+v forecast=%+v",
			wIdle.CurrentCycle, wIdle.PreviousCycle, wIdle.AccountingCycle, wIdle.ForecastSegment)
	}

	// Second idle poll reporting only remaining_percent=100 (nil used_percent) also stays provisional.
	idle2Start := idle2At - 500
	idle2End := idle2Start + duration*1000
	if _, err := s.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: a.Provider, Account: a.Account,
		Windows: []WindowInput{{
			ProviderWindowID: id, WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "family", ModelScopeKey: "gemini",
			Source: "api_query", SourceObservationID: "idle-rem-only",
			ObservedAtMS: idle2At, BoundaryAccuracy: "exact",
			CycleStartMS: &idle2Start, CycleEndMS: &idle2End, DurationSeconds: new(duration),
			RemainingPercent: float64Pointer(100),
		}},
	}}}); err != nil {
		t.Fatalf("write remaining-only idle poll: %v", err)
	}
	var unattachedProvisional int
	if err := s.store.SQLDB().QueryRow(`select count(*) from account_quota_snapshots where cycle_id is null and boundary_accuracy = 'unknown'`).Scan(&unattachedProvisional); err != nil || unattachedProvisional != 2 {
		t.Fatalf("unattached provisional snapshots = %d (err=%v), want 2", unattachedProvisional, err)
	}

	// First real usage locks Cycle 2 at c2Start (+222s after idle1At), exposing Cycle 1 as PreviousPeriod immediately.
	writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c2Start+projectionTestHour, c2Start, duration, float64Pointer(4.77))
	writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c2Start+2*projectionTestHour, c2Start, duration, float64Pointer(6.0))
	w2 := queryProjection(t, s, a, c2Start+2*projectionTestHour, id)
	if w2.CurrentCycle == nil || w2.CurrentCycle.ActualStartMS != c2Start || w2.CurrentCycle.ScheduledEndMS == nil || *w2.CurrentCycle.ScheduledEndMS != c2End {
		t.Fatalf("cycle 2 did not anchor at real start: %+v", w2.CurrentCycle)
	}
	if c, f := w2.AccountingCycle, w2.ForecastSegment; c == nil || !c.Complete || c.StartMS != c2Start || c.EndMS != c2End ||
		f == nil || !f.Eligible || f.TransitionKind != "scheduled" || f.UsedPercent != 6.0 {
		t.Fatalf("cycle 2 projection invalid: accounting=%+v forecast=%+v", c, f)
	}
	requireDisplayPeriod(t, w2, c1Start, c1End, c1Start, c1End, "scheduled", "exact", 0)

	// Cycle 3 opens at c2End; Cycle 2 cleanly becomes PreviousPeriod.
	writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c3Start+5*60_000, c3Start, duration, float64Pointer(3.26))
	w3 := queryProjection(t, s, a, c3Start+5*60_000, id)
	requireDisplayPeriod(t, w3, c2Start, c2End, c2Start, c2End, "scheduled", "exact", 0)
}

func TestQuotaProjectionAntigravityLegacyProvisionalCycleRepair(t *testing.T) {
	const duration = int64(5 * 3600)
	const id = "gemini-models:gemini-5h"
	for _, tc := range []struct {
		name    string
		shiftMS int64
	}{
		{"stale_read_keeps_opening", 0},
		{"shift_plus_30s", 30_000},
		{"shift_plus_222s", 222_000},
		{"shift_plus_639s", 639_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c1Start := projectionTestBase
			c1End := c1Start + duration*1000
			provStart := c1End + 2*projectionTestHour
			provObs := provStart + 1_000
			provEnd := provStart + duration*1000
			realStart := provStart + tc.shiftMS
			realEnd := realStart + duration*1000
			realObs := realStart + projectionTestHour
			nextStart := realEnd
			nextObs := nextStart + 5*60_000

			s := newQuotaSnapshotTestService(t, nextStart+duration*1000)
			a := projectionTestAccount("antigravity")

			// Seed Cycle 1 and a legacy rc.6 provisional-zero active Cycle 2.
			writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c1Start+projectionTestHour, c1Start, duration, float64Pointer(30))
			// Close Cycle 1 via idle poll, then manually turn the idle 0% poll into a legacy rc.6 active cycle.
			writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", provObs, provStart, duration, float64Pointer(0))
			db := s.store.SQLDB()
			var activationID, idleObsID int64
			if err := db.QueryRow(`select activation_id, observation_id from account_quota_snapshots where observed_at_ms = ?`, provObs).Scan(&activationID, &idleObsID); err != nil {
				t.Fatalf("read seeded activation/obs: %v", err)
			}
			res, err := db.Exec(`insert into account_quota_cycles (
				activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
				actual_start_ms, duration_seconds, boundary_accuracy, first_observation_id, last_observation_id,
				created_at_ms, updated_at_ms
			) values (?, ?, 'active', ?, ?, ?, ?, 'exact', ?, ?, ?, ?)`,
				activationID, fmt.Sprintf("%d:%d:%d", provStart, provEnd, duration),
				provStart, provEnd, provStart, duration, idleObsID, idleObsID, provObs, provObs)
			if err != nil {
				t.Fatalf("insert legacy provisional cycle: %v", err)
			}
			legacyCycleID, _ := res.LastInsertId()
			if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'exact' where observed_at_ms = ?`, legacyCycleID, provObs); err != nil {
				t.Fatalf("attach legacy provisional snapshot: %v", err)
			}

			// Confirm legacy provisional-only cycle is NOT trusted before real usage arrives.
			wBefore := queryProjection(t, s, a, provObs, id)
			if wBefore.AccountingCycle != nil || wBefore.ForecastSegment == nil || wBefore.ForecastSegment.Eligible || wBefore.ForecastSegment.TransitionKind != "provisional" {
				t.Fatalf("legacy 0%%-only cycle must remain provisional: accounting=%+v forecast=%+v", wBefore.AccountingCycle, wBefore.ForecastSegment)
			}
			if tc.shiftMS == 0 {
				writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", provStart+60_000, c1Start, duration, float64Pointer(3))
				writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", provStart+180_000, provStart+300_000, duration, float64Pointer(4))
				var first, attached int64
				if err := db.QueryRow(`select c.first_observation_id, s.cycle_id from account_quota_cycles c cross join account_quota_snapshots s where c.id = ? and s.observed_at_ms = ?`,
					legacyCycleID, provObs).Scan(&first, &attached); err != nil || first != idleObsID || attached != legacyCycleID {
					t.Fatalf("stale reading replaced legacy opening: first=%d attached=%d err=%v", first, attached, err)
				}
				return
			}

			// First real non-zero observation repairs the legacy provisional cycle in-place.
			writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", realObs, realStart, duration, float64Pointer(4.77))
			wAfter := queryProjection(t, s, a, realObs, id)
			if wAfter.CurrentCycle == nil || wAfter.CurrentCycle.ID != legacyCycleID || wAfter.CurrentCycle.ActualStartMS != realStart ||
				wAfter.CurrentCycle.ScheduledEndMS == nil || *wAfter.CurrentCycle.ScheduledEndMS != realEnd {
				t.Fatalf("legacy provisional cycle was not repaired in-place: %+v", wAfter.CurrentCycle)
			}
			if c, f := wAfter.AccountingCycle, wAfter.ForecastSegment; c == nil || !c.Complete || c.StartMS != realStart || c.EndMS != realEnd ||
				f == nil || !f.Eligible || f.UsedPercent != 4.77 {
				t.Fatalf("repaired cycle projection invalid: accounting=%+v forecast=%+v", c, f)
			}
			requireDisplayPeriod(t, wAfter, c1Start, c1End, c1Start, c1End, "scheduled", "exact", 0)

			// After rolling over to Cycle 3, the repaired Cycle 2 cleanly becomes PreviousPeriod.
			writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", nextObs, nextStart, duration, float64Pointer(2.5))
			wNext := queryProjection(t, s, a, nextObs, id)
			requireDisplayPeriod(t, wNext, realStart, realEnd, realStart, realEnd, "scheduled", "exact", 0)
		})
	}
}

func TestQuotaProjectionAntigravityIdleResetKeepsObservedSeam(t *testing.T) {
	const duration = int64(5 * 3600)
	const id = "gemini-models:gemini-5h"
	start := projectionTestBase
	resetAt := start + 2*projectionTestHour
	newBoundary := resetAt - 1_500
	s := newQuotaSnapshotTestService(t, resetAt+duration*1000)
	a := projectionTestAccount("antigravity")
	write := func(at, boundary int64, used float64) {
		t.Helper()
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", at, boundary, duration, float64Pointer(used))
	}
	write(start+projectionTestHour, start, 40)
	write(resetAt, newBoundary, 0)
	at := resetAt + 2*60_000
	write(at, newBoundary, 5)
	w := queryProjection(t, s, a, at, id)
	if w.CurrentCycle == nil || w.PreviousCycle == nil || w.PreviousCycle.ActualEndMS == nil ||
		w.CurrentCycle.ActualStartMS != resetAt || *w.PreviousCycle.ActualEndMS != resetAt {
		t.Fatalf("reset seam overlaps or is missing: current=%+v previous=%+v", w.CurrentCycle, w.PreviousCycle)
	}
	requireDisplayPeriod(t, w, start, resetAt, start, start+duration*1000, "early_reset", "derived", 0)
}

func TestQuotaProjectionLegacyCanonicalizedRowsRecoveryAndStrictRejection(t *testing.T) {
	// Helper to overwrite a persisted snapshot row's stored geometry to simulate rc.5/rc.6
	// applyActiveCycleBoundary canonicalization while retaining the original content_hash.
	canonicalizeRowInDB := func(t *testing.T, s *Service, observedAtMS int64, storedStart, storedEnd int64, storedMode, storedAcc string, origSnap model.AccountQuotaSnapshot) {
		t.Helper()
		origHash := model.QuotaSnapshotContentHash(origSnap)
		res, err := s.store.SQLDB().Exec(`update account_quota_snapshots
			set window_mode = ?, boundary_accuracy = ?, cycle_start_ms = ?, cycle_end_ms = ?, content_hash = ?
			where observed_at_ms = ?`,
			storedMode, storedAcc, storedStart, storedEnd, origHash, observedAtMS)
		if err != nil {
			t.Fatalf("canonicalize row at %d: %v", observedAtMS, err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("canonicalize row at %d affected %d rows, want 1", observedAtMS, n)
		}
	}

	loadStoredSnapshot := func(t *testing.T, s *Service, observedAtMS int64) model.AccountQuotaSnapshot {
		t.Helper()
		var snap model.AccountQuotaSnapshot
		var start, end, dur int64
		var used float64
		if err := s.store.SQLDB().QueryRow(`select
			s.provider, s.provider_window_id, s.window_kind, s.window_mode, s.model_scope_kind,
			coalesce(s.model_scope_key, ''), coalesce(s.model_ids_json, ''), s.scope_fingerprint,
			coalesce(o.inventory_scope_key, ''), s.source, coalesce(s.source_observation_id, ''),
			s.observed_at_ms, s.boundary_accuracy, s.cycle_start_ms, s.cycle_end_ms, s.duration_seconds,
			s.used_percent, coalesce(s.quota_unit, ''), coalesce(s.reset_credits_json, ''),
			coalesce(s.plan_type, ''), coalesce(s.window_label, ''), coalesce(s.description, '')
			from account_quota_snapshots s
			left join account_quota_observations o on o.id = s.observation_id
			where s.observed_at_ms = ?`, observedAtMS).Scan(
			&snap.Provider, &snap.ProviderWindowID, &snap.WindowKind, &snap.WindowMode, &snap.ModelScopeKind,
			&snap.ModelScopeKey, &snap.ModelIDsJSON, &snap.ScopeFingerprint,
			&snap.InventoryScopeKey, &snap.Source, &snap.SourceObservationID,
			&snap.ObservedAtMS, &snap.BoundaryAccuracy, &start, &end, &dur,
			&used, &snap.QuotaUnit, &snap.ResetCreditsJSON,
			&snap.PlanType, &snap.WindowLabel, &snap.Description,
		); err != nil {
			t.Fatalf("load stored snapshot at %d: %v", observedAtMS, err)
		}
		snap.CycleStartMS, snap.CycleEndMS, snap.DurationSeconds, snap.UsedPercent = &start, &end, &dur, &used
		return snap
	}

	t.Run("recovers_legacy_antigravity_1s_jitter_with_opening_zero_corroboration", func(t *testing.T) {
		const duration = int64(5 * 3600)
		const id = "gemini-models:gemini-5h"
		c1Start := projectionTestBase
		c1End := c1Start + duration*1000
		c2Start := c1End + 2*projectionTestHour
		c2End := c2Start + duration*1000
		s := newQuotaSnapshotTestService(t, c2End)
		a := projectionTestAccount("antigravity")

		// Build a Cycle 1 whose first row is a legacy rc.6 opening 0% at c1Start (obs = c1Start + 238ms)
		// and subsequent non-zero rows were originally +1s (c1Start+1000) before rc.6 canonicalized them.
		obs0 := c1Start + 238
		obs1 := c1Start + projectionTestHour
		obs2 := c1Start + 2*projectionTestHour
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", obs1, c1Start, duration, float64Pointer(17.7))
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", obs2, c1Start, duration, float64Pointer(25.6))

		// Inject the legacy rc.6 opening 0% row at obs0 and link first_observation_id to it.
		db := s.store.SQLDB()
		var cycle1ID, windowID, activationID, templateObsID int64
		var accountKey string
		if err := db.QueryRow(`select s.cycle_id, s.logical_window_id, s.activation_id, s.observation_id, s.account_key
			from account_quota_snapshots s where s.observed_at_ms = ?`, obs1).Scan(&cycle1ID, &windowID, &activationID, &templateObsID, &accountKey); err != nil {
			t.Fatalf("read cycle1 metadata: %v", err)
		}
		obsRes, err := db.Exec(`insert into account_quota_observations (
			observation_hash, account_key, provider, source, source_observation_id,
			inventory_scope_key, inventory_mode, observed_at_ms, lifecycle_applied, created_at_ms
		) select 'legacy-zero-obs-hash', account_key, provider, source, 'legacy-zero-obs',
			inventory_scope_key, inventory_mode, ?, 1, ? from account_quota_observations where id = ?`, obs0, obs0, templateObsID)
		if err != nil {
			t.Fatalf("insert legacy zero observation: %v", err)
		}
		obs0ID, _ := obsRes.LastInsertId()
		snap0 := loadStoredSnapshot(t, s, obs1)
		snap0.ObservedAtMS = obs0
		snap0.SourceObservationID = "legacy-zero-obs"
		snap0.UsedPercent = float64Pointer(0)
		snap0Hash := model.QuotaSnapshotContentHash(snap0)
		if _, err := db.Exec(`insert into account_quota_snapshots (
			observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			model_ids_json, scope_fingerprint, content_hash, source, source_observation_id,
			observed_at_ms, boundary_accuracy, cycle_start_ms, cycle_end_ms, duration_seconds,
			used_percent, created_at_ms
		) select ?, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			model_ids_json, scope_fingerprint, ?, source, 'legacy-zero-obs',
			?, 'exact', ?, ?, ?, 0, ? from account_quota_snapshots where observed_at_ms = ?`,
			obs0ID, snap0Hash, obs0, c1Start, c1End, duration, obs0, obs1); err != nil {
			t.Fatalf("insert legacy zero snapshot: %v", err)
		}
		if _, err := db.Exec(`update account_quota_cycles set first_observation_id = ? where id = ?`, obs0ID, cycle1ID); err != nil {
			t.Fatalf("link first_observation_id to legacy zero: %v", err)
		}

		// Rewrite obs1 and obs2 content_hash to simulate +1s original input canonicalized to c1Start.
		for _, at := range []int64{obs1, obs2} {
			orig := loadStoredSnapshot(t, s, at)
			s1, e1 := c1Start+1000, c1End+1000
			orig.CycleStartMS, orig.CycleEndMS = &s1, &e1
			canonicalizeRowInDB(t, s, at, c1Start, c1End, "fixed", "exact", orig)
		}

		// While Cycle 1 is active, both Complete and ForecastSegment must recover.
		w1 := queryProjection(t, s, a, obs2, id)
		if c, f := w1.AccountingCycle, w1.ForecastSegment; c == nil || !c.Complete || f == nil || !f.Eligible || f.UsedPercent != 25.6 {
			t.Fatalf("legacy +1s cycle 1 active projection failed: accounting=%+v forecast=%+v", c, f)
		}

		// After Cycle 2 opens, Cycle 1 must recover cleanly as PreviousPeriod.
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c2Start+5*60_000, c2Start, duration, float64Pointer(4))
		w2 := queryProjection(t, s, a, c2Start+5*60_000, id)
		requireDisplayPeriod(t, w2, c1Start, c1End, c1Start, c1End, "scheduled", "exact", 0)
	})

	t.Run("recovers_legacy_non_shared_claude_subsecond_jitter", func(t *testing.T) {
		const duration = int64(7 * 24 * 3600)
		const id = "seven-day-sonnet"
		c1Start := projectionTestBase
		c1End := c1Start + duration*1000
		c2Start := c1End + projectionTestHour
		c2End := c2Start + duration*1000
		s := newQuotaSnapshotTestService(t, c2End)
		a := projectionTestAccount("claude")

		obs1 := c1Start + projectionTestHour
		obs2 := c1Start + 2*projectionTestHour
		writeProjectionObservation(t, s, a, id, "weekly", "sonnet", "api_query", "exact", obs1, c1Start, duration, float64Pointer(10))
		writeProjectionObservation(t, s, a, id, "weekly", "sonnet", "api_query", "exact", obs2, c1Start, duration, float64Pointer(18))
		orig := loadStoredSnapshot(t, s, obs2)
		s1, e1 := c1Start+340, c1End+340
		orig.CycleStartMS, orig.CycleEndMS = &s1, &e1
		canonicalizeRowInDB(t, s, obs2, c1Start, c1End, "fixed", "exact", orig)

		w1 := queryProjection(t, s, a, obs2, id)
		if c, f := w1.AccountingCycle, w1.ForecastSegment; c == nil || !c.Complete || f == nil || !f.Eligible || f.UsedPercent != 18 {
			t.Fatalf("legacy non-shared claude +340ms failed: accounting=%+v forecast=%+v", c, f)
		}
		writeProjectionObservation(t, s, a, id, "weekly", "sonnet", "api_query", "exact", c2Start+projectionTestHour, c2Start, duration, float64Pointer(3))
		w2 := queryProjection(t, s, a, c2Start+projectionTestHour, id)
		requireDisplayPeriod(t, w2, c1Start, c1End, c1Start, c1End, "scheduled", "exact", 0)
	})

	t.Run("recovers_confirmed_legacy_idle_shift", func(t *testing.T) {
		const duration = int64(5 * 3600)
		const id = "gemini-models:gemini-5h"
		for _, tc := range []struct {
			name  string
			shift int64
		}{
			{"222s", 222_000}, {"639s", 639_000}, {"late_prefix", 222_000}, {"before_opening", 222_000},
			{"conflicting_tail", 222_000}, {"same_clock_conflict", 222_000},
			{"derived_witness", 222_000},
		} {
			t.Run(tc.name, func(t *testing.T) {
				shift := tc.shift
				start, end := projectionTestBase, projectionTestBase+duration*1000
				realStart, realEnd := start+shift, end+shift
				obs0, obs1, obs2 := start+1_157, start+projectionTestHour, start+3*projectionTestHour
				s := newQuotaSnapshotTestService(t, realEnd+duration*1000)
				a := projectionTestAccount("antigravity")
				write := func(at, boundary int64, used float64) {
					t.Helper()
					writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", at, boundary, duration, float64Pointer(used))
				}
				// The opening zero provided the stored cycle; later samples
				// originally saw a later boundary.
				write(obs0, start, 1)
				write(obs1, start, 4.77)
				write(obs2, start, 6)
				var activationID, cycleID int64
				if err := s.store.SQLDB().QueryRow(`select activation_id, cycle_id from account_quota_snapshots where observed_at_ms = ?`, obs0).Scan(&activationID, &cycleID); err != nil {
					t.Fatal(err)
				}
				opening := loadStoredSnapshot(t, s, obs0)
				opening.UsedPercent = float64Pointer(0)
				if _, err := s.store.SQLDB().Exec(`update account_quota_snapshots set used_percent = 0, content_hash = ? where observed_at_ms = ?`,
					model.QuotaSnapshotContentHash(opening), obs0); err != nil {
					t.Fatal(err)
				}
				accuracy := "exact"
				if tc.name == "derived_witness" {
					accuracy = "derived"
				}
				for _, at := range []int64{obs1, obs2} {
					orig := loadStoredSnapshot(t, s, at)
					orig.CycleStartMS, orig.CycleEndMS = &realStart, &realEnd
					orig.BoundaryAccuracy = accuracy
					canonicalizeRowInDB(t, s, at, start, end, "fixed", "exact", orig)
				}
				if tc.name == "late_prefix" || tc.name == "before_opening" || tc.name == "same_clock_conflict" {
					switch tc.name {
					case "late_prefix":
						write(start+120_000, start, 10)
					case "before_opening":
						write(start+500, start, 10)
					case "same_clock_conflict":
						write(obs2+1, start, 6)
						write(obs2+2, start, 6)
						for i, at := range []int64{obs2, obs2 + 1, obs2 + 2} {
							orig := loadStoredSnapshot(t, s, at)
							shift := int64(i-1) * 1000
							adjustedStart, adjustedEnd := realStart+shift, realEnd+shift
							orig.CycleStartMS, orig.CycleEndMS = &adjustedStart, &adjustedEnd
							canonicalizeRowInDB(t, s, at, adjustedStart, adjustedEnd, "fixed", "exact", orig)
						}
						if _, err := s.store.SQLDB().Exec(`update account_quota_snapshots set observed_at_ms = ? where observed_at_ms between ? and ?`, obs2, obs2+1, obs2+2); err != nil {
							t.Fatal(err)
						}
					}
					w := queryProjection(t, s, a, obs2, id)
					if c := w.AccountingCycle; c != nil && c.Complete && c.StartMS == realStart {
						t.Fatalf("%s must veto the corrected active period: %+v", tc.name, c)
					}
					at := realEnd + 5*60_000
					write(at, realEnd, 2)
					if c := queryProjection(t, s, a, at, id).AccountingCycle; c == nil || c.PreviousPeriod != nil {
						t.Fatalf("%s must veto previous period: %+v", tc.name, c)
					}
					return
				}
				w := queryProjection(t, s, a, obs2, id)
				if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || !c.Complete || c.StartMS != realStart || c.EndMS != realEnd ||
					f == nil || !f.Eligible || f.UsedPercent != 6 {
					t.Fatalf("legacy provisional shift: accounting=%+v forecast=%+v", c, f)
				}
				insideTail := end + 60_000
				w = queryProjection(t, s, a, insideTail, id)
				if w.Stale || w.CurrentCycle == nil || w.CurrentCycle.ID != cycleID || w.CurrentCycle.ActivationID != activationID || w.CurrentCycle.ActualStartMS != realStart ||
					w.CycleEndMS == nil || *w.CycleEndMS != realEnd || w.ForecastSegment == nil || !w.ForecastSegment.Eligible {
					t.Fatalf("corrected active boundary was not used between deadlines: %+v", w)
				}
				if w.BoundaryAccuracy != accuracy || w.CurrentCycle.BoundaryAccuracy != accuracy {
					t.Fatalf("corrected boundary retained opening accuracy instead of %q: %q/%q", accuracy, w.BoundaryAccuracy, w.CurrentCycle.BoundaryAccuracy)
				}
				if tc.name == "conflicting_tail" {
					write(insideTail, start, 8)
					at := realEnd + 5*60_000
					write(at, realEnd, 2)
					if c := queryProjection(t, s, a, at, id).AccountingCycle; c == nil || c.PreviousPeriod != nil {
						t.Fatalf("conflicting attached reading in shifted tail must veto previous period: %+v", c)
					}
					return
				}
				at := realEnd + 5*60_000
				write(at, realEnd, 2)
				w = queryProjection(t, s, a, at, id)
				requireDisplayPeriod(t, w, realStart, realEnd, realStart, realEnd, "scheduled", accuracy, 0)
			})
		}
	})

	t.Run("strictly_rejects_large_shift_and_inherited_unknown_timing", func(t *testing.T) {
		const duration = int64(5 * 3600)
		const id = "gemini-models:gemini-5h"
		for _, tc := range []struct {
			name   string
			mutate func(orig *model.AccountQuotaSnapshot, c1Start, c1End int64)
		}{
			{
				name: "legacy_closed_222s_provisional_drift",
				mutate: func(orig *model.AccountQuotaSnapshot, c1Start, c1End int64) {
					s1, e1 := c1Start+222_000, c1End+222_000
					orig.CycleStartMS, orig.CycleEndMS = &s1, &e1
				},
			},
			{
				name: "legacy_mid_cycle_4day_shift",
				mutate: func(orig *model.AccountQuotaSnapshot, c1Start, c1End int64) {
					s1, e1 := c1Start+345_179_000, c1End+345_179_000
					orig.CycleStartMS, orig.CycleEndMS = &s1, &e1
				},
			},
			{
				name: "legacy_inherited_unknown_nil_timing",
				mutate: func(orig *model.AccountQuotaSnapshot, _, _ int64) {
					orig.WindowMode = "unknown"
					orig.BoundaryAccuracy = "unknown"
					orig.CycleStartMS = nil
					orig.CycleEndMS = nil
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c1Start := projectionTestBase
				c1End := c1Start + duration*1000
				c2Start := c1End + 2*projectionTestHour
				c2End := c2Start + duration*1000
				s := newQuotaSnapshotTestService(t, c2End)
				a := projectionTestAccount("antigravity")

				obs1 := c1Start + projectionTestHour
				obs2 := c1Start + 2*projectionTestHour
				writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", obs1, c1Start, duration, float64Pointer(10))
				writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", obs2, c1Start, duration, float64Pointer(20))
				orig := loadStoredSnapshot(t, s, obs2)
				tc.mutate(&orig, c1Start, c1End)
				canonicalizeRowInDB(t, s, obs2, c1Start, c1End, "fixed", "exact", orig)

				w1 := queryProjection(t, s, a, obs2, id)
				if c, f := w1.AccountingCycle, w1.ForecastSegment; c == nil || c.Complete || f == nil || f.Eligible {
					t.Fatalf("%s must stay rejected while active: accounting=%+v forecast=%+v", tc.name, c, f)
				}
				writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", c2Start+5*60_000, c2Start, duration, float64Pointer(4))
				w2 := queryProjection(t, s, a, c2Start+5*60_000, id)
				if w2.AccountingCycle == nil || w2.AccountingCycle.PreviousPeriod != nil {
					t.Fatalf("%s must not publish PreviousPeriod: accounting=%+v", tc.name, w2.AccountingCycle)
				}
			})
		}
	})
}

func TestQuotaProjectionAntigravityScheduledIdleRejectsExpiredRestart(t *testing.T) {
	const duration = int64(5 * 3600)
	const id = "gemini-models:gemini-5h"
	start, end := projectionTestBase, projectionTestBase+duration*1000
	s := newQuotaSnapshotTestService(t, end+projectionTestHour)
	a := projectionTestAccount("antigravity")
	write := func(at, boundary int64, used float64) {
		t.Helper()
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", at, boundary, duration, float64Pointer(used))
	}
	write(start+projectionTestHour, start, 25)
	write(end+1_000, end, 0)
	for i, accuracy := range []string{"exact", "unknown", "estimated"} {
		at := end + 2_000 + int64(i)
		writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", accuracy, at, start, duration, float64Pointer(30))
		if w := queryProjection(t, s, a, at, id); w.CurrentCycle != nil || w.PreviousCycle == nil {
			t.Fatalf("expired %s reading reopened the predecessor: current=%+v previous=%+v", accuracy, w.CurrentCycle, w.PreviousCycle)
		}
	}
	write(end+60_000, end-1_000, 3)
	w := queryProjection(t, s, a, end+60_000, id)
	if w.CurrentCycle == nil || w.CurrentCycle.ActualStartMS != end || w.PreviousCycle == nil ||
		w.PreviousCycle.ActualEndMS == nil || *w.PreviousCycle.ActualEndMS != end {
		t.Fatalf("scheduled rollover did not preserve the closed seam: current=%+v previous=%+v", w.CurrentCycle, w.PreviousCycle)
	}
}

func TestQuotaProjectionAntigravitySameDeadlineResetKeepsSuccessor(t *testing.T) {
	const duration = int64(5 * 3600)
	const id = "gemini-models:gemini-5h"
	for _, tc := range []struct{ remainingOnly, sliding, expired bool }{
		{false, false, false}, {true, false, false}, {false, true, false}, {true, true, false}, {false, true, true},
	} {
		t.Run(fmt.Sprintf("remaining_only_%t_sliding_%t_expired_%t", tc.remainingOnly, tc.sliding, tc.expired), func(t *testing.T) {
			start := projectionTestBase
			end := start + duration*1000
			s := newQuotaSnapshotTestService(t, end)
			a := projectionTestAccount("antigravity")
			writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", start+100, start, duration, float64Pointer(40))
			seam := start + 1_000
			zeroStart, zeroEnd := start, end
			if tc.sliding {
				seam = start + 30_000
				zeroStart, zeroEnd = seam, end+30_000
			}
			zero := WindowInput{ProviderWindowID: id, WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "family", ModelScopeKey: "gemini",
				Source: "api_query", SourceObservationID: "refill-zero", ObservedAtMS: seam, BoundaryAccuracy: "exact", CycleStartMS: &zeroStart, CycleEndMS: &zeroEnd, DurationSeconds: new(duration)}
			if tc.remainingOnly {
				zero.RemainingPercent = float64Pointer(100)
			} else {
				zero.UsedPercent = float64Pointer(0)
			}
			if _, err := s.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{Provider: a.Provider, Account: a.Account, Windows: []WindowInput{zero}}}}); err != nil {
				t.Fatal(err)
			}
			if tc.sliding {
				if w := queryProjection(t, s, a, seam, id); w.CurrentCycle != nil {
					t.Fatalf("the sliding zero must not start a new interval: %+v", w.CurrentCycle)
				}
			}
			if tc.expired {
				at := end + 500
				writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", at, start+1_000, duration, float64Pointer(39))
				if w := queryProjection(t, s, a, at, id); w.CurrentCycle != nil {
					t.Fatalf("jittered input reopened a canonically expired cycle: %+v", w.CurrentCycle)
				}
				return
			}
			at := start + 60_000
			writeProjectionObservation(t, s, a, id, "five_hour", "gemini", "api_query", "exact", at, start, duration, float64Pointer(39))
			var previousEnd, currentStart int64
			if err := s.store.SQLDB().QueryRow(`select p.actual_end_ms, c.actual_start_ms from account_quota_cycles p join account_quota_cycles c on c.activation_id = p.activation_id where p.end_reason = 'early_reset' and c.state = 'active'`).Scan(&previousEnd, &currentStart); err != nil || previousEnd != seam || currentStart != seam {
				t.Fatalf("reset did not keep a contiguous successor: closed=%d active=%d err=%v", previousEnd, currentStart, err)
			}
			w := queryProjection(t, s, a, at, id)
			if c := w.AccountingCycle; c == nil || !c.Complete || c.RefillCount != 1 || c.LastRefillAtMS == nil || *c.LastRefillAtMS != seam {
				t.Fatalf("confirmed same-deadline refill was lost: %+v", c)
			}
		})
	}
}

func TestQuotaProjectionClaudeUntimedProgressRequiresSharedScope(t *testing.T) {
	const duration = int64(5 * 3600)
	for _, tc := range []struct{ id, scope string }{{"five-hour", ""}, {"five-hour-sonnet", "sonnet"}} {
		t.Run(tc.id, func(t *testing.T) {
			start := projectionTestBase
			s := newQuotaSnapshotTestService(t, start+duration*1000)
			a := projectionTestAccount("claude")
			writeProjectionObservation(t, s, a, tc.id, "five_hour", tc.scope, "response_header", "exact", start+60_000, start, duration, float64Pointer(10))
			at := start + 120_000
			writeProjectionObservation(t, s, a, tc.id, "five_hour", tc.scope, "response_header", "unknown", at, 0, duration, float64Pointer(20))
			f := queryProjection(t, s, a, at, tc.id).ForecastSegment
			if f == nil || f.Eligible != (tc.scope == "") {
				t.Fatalf("untimed progress forecast for %q: %+v", tc.id, f)
			}
		})
	}
}

func TestQuotaProjectionDerivedBatchKeepsReportedBoundaries(t *testing.T) {
	const duration = int64(5 * 3600)
	for _, provider := range []string{"antigravity", "claude"} {
		for _, shift := range []int64{1_000, 30_000} {
			t.Run(fmt.Sprintf("%s/%d", provider, shift), func(t *testing.T) {
				id := "gemini-models:gemini-5h"
				if provider == "claude" {
					id = "five-hour-sonnet"
				}
				start := projectionTestBase
				s := newQuotaSnapshotTestService(t, start+duration*1000)
				a := projectionTestAccount(provider)
				req := WriteRequest{}
				for i, offset := range []int64{0, shift} {
					boundary := start + offset
					end := boundary + duration*1000
					at := start + int64(i+1)*60_000
					req.Entries = append(req.Entries, WriteEntry{Provider: a.Provider, Account: a.Account, Windows: []WindowInput{{
						ProviderWindowID: id, WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "family", ModelScopeKey: "model",
						Source: "response_header", SourceObservationID: fmt.Sprint(i), ObservedAtMS: at, BoundaryAccuracy: "derived", CycleStartMS: &boundary,
						CycleEndMS: &end, DurationSeconds: new(duration), UsedPercent: float64Pointer(float64(i+1) * 10),
					}}})
				}
				if _, err := s.Write(context.Background(), req); err != nil {
					t.Fatal(err)
				}
				at := start + 120_000
				var reported int64
				if err := s.store.SQLDB().QueryRow(`select cycle_start_ms from account_quota_snapshots where observed_at_ms = ?`, at).Scan(&reported); err != nil || reported != start+shift {
					t.Fatalf("batched header lost its reported boundary: got %d, want %d (err=%v)", reported, start+shift, err)
				}
				f := queryProjection(t, s, a, at, id).ForecastSegment
				if f == nil || f.Eligible != (shift == 1_000) {
					t.Fatalf("forecast for header shift %d: %+v", shift, f)
				}
			})
		}
	}
}

func TestQuotaProjectionCodexIdleGapPreviousAndApiQueryAfterHeaderJitter(t *testing.T) {
	const duration = codexWeekSeconds
	const id = "weekly"
	oldStart := projectionTestBase
	oldEnd := oldStart + duration*1000
	scheduledStart := oldEnd + 2*projectionTestHour // 2h idle gap (> 60s jitter)
	requestAt := scheduledStart - 1155              // PHX response_header jitter
	s := newQuotaSnapshotTestService(t, scheduledStart+duration*1000)
	a := QueryAccount{RowKey: "codex", Provider: "codex", Account: quotaSnapshotTestAccount()}

	writeCodexInspectionWindows(t, s, oldStart+60_000, codexInspectionWindow(id, oldStart, duration, 75, nil))
	// Idle 0% poll after previous cycle expired keeps AccountingCycle nil and PreviousCycle forecastEligible.
	writeCodexInspectionWindows(t, s, oldEnd+projectionTestHour, codexInspectionWindow(id, oldEnd+projectionTestHour, duration, 0, nil))
	idle := queryProjection(t, s, a, oldEnd+projectionTestHour, id)
	if idle.AccountingCycle != nil || idle.ForecastSegment == nil || idle.ForecastSegment.TransitionKind != "provisional" ||
		idle.PreviousCycle == nil || !idle.PreviousCycle.ForecastEligible || idle.PreviousCycle.EndReason != "scheduled" {
		t.Fatalf("idle codex state unexpected: accounting=%+v forecast=%+v previous=%+v", idle.AccountingCycle, idle.ForecastSegment, idle.PreviousCycle)
	}

	// Opening header starts the new weekly cycle with -1155ms jitter and exposes the complete scheduled prior across the 2h idle gap.
	if err := s.WriteUsageEvents(context.Background(), []usage.Event{{
		TimestampMS: requestAt, Provider: "codex", Model: "gpt-5.6-sol", AnalyticsModel: "gpt-5.6-sol",
		AuthFileSnapshot: a.Account.AuthFileSnapshot, AuthProviderSnapshot: "codex", AuthIndex: a.Account.AuthIndex,
		AccountSnapshot: a.Account.AccountSnapshot, RequestID: "codex-weekly-open",
		ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
			PlanType: "pro", Secondary: &usage.HeaderQuotaWindow{
				UsedPercent: float64Pointer(0), ResetAtMS: scheduledStart + duration*1000, WindowMinutes: float64Pointer(10080),
			},
		}},
	}}); err != nil {
		t.Fatalf("write codex weekly header: %v", err)
	}
	// Later api_query/inspection refresh at 11% must keep the jittered cycle confirmed (never demote to provisional).
	writeCodexInspectionWindows(t, s, scheduledStart+10*60_000, codexInspectionWindow(id, scheduledStart, duration, 11, nil))
	w := queryProjection(t, s, a, scheduledStart+10*60_000, id)
	if c, f := w.AccountingCycle, w.ForecastSegment; c == nil || !c.Complete || c.PreviousStartMS == nil || c.PreviousEndMS == nil ||
		*c.PreviousStartMS != oldStart || *c.PreviousEndMS != oldEnd ||
		f == nil || !f.Eligible || f.TransitionKind != "scheduled" || f.UsedPercent != 11 {
		t.Fatalf("codex idle-gap prior or post-header inspection regressed: accounting=%+v forecast=%+v", c, f)
	}

	// List-mode skip of previous_period evidence preserves AccountingCycle (with PreviousStartMS/EndMS) and ForecastSegment.
	skip := false
	res, err := s.Query(context.Background(), QueryRequest{
		Accounts:                      []QueryAccount{a},
		NowMS:                         scheduledStart + 10*60_000,
		IncludePreviousPeriodEvidence: &skip,
	})
	if err != nil || len(res.Items) != 1 || len(res.Items[0].Windows) != 1 {
		t.Fatalf("query without previous_period evidence failed: res=%+v err=%v", res, err)
	}
	listWin := res.Items[0].Windows[0]
	if listWin.AccountingCycle == nil || listWin.AccountingCycle.PreviousPeriod != nil ||
		listWin.AccountingCycle.PreviousStartMS == nil || *listWin.AccountingCycle.PreviousStartMS != oldStart ||
		listWin.ForecastSegment == nil || !listWin.ForecastSegment.Eligible {
		t.Fatalf("list-mode skip broke accounting/forecast: %+v", listWin)
	}

	// Exercise the codex five-hour response_header jitter pull (c.ActualStartMS == requestAt != scheduledStart)
	// and verify a subsequent api_query/inspection poll keeps AccountingCycle and ForecastSegment confirmed,
	// and that IncludePreviousPeriodEvidence=true populates PreviousPeriod while false omits only PreviousPeriod.
	const fiveH = codexFiveHourSeconds
	fiveOldStart := projectionTestBase
	fiveOldEnd := fiveOldStart + fiveH*1000
	fiveSchedStart := fiveOldEnd + 2*projectionTestHour
	fiveReqAt := fiveSchedStart - 1155
	s5 := newQuotaSnapshotTestService(t, fiveSchedStart+fiveH*1000)
	writeCodexFiveHourHeader(t, s5, fiveOldStart+60_000, fiveOldStart, 60, nil)
	writeCodexFiveHourHeader(t, s5, fiveReqAt, fiveSchedStart, 0, nil)
	writeCodexInspectionWindows(t, s5, fiveSchedStart+10*60_000, codexInspectionWindow("five-hour", fiveSchedStart, fiveH, 11, nil))
	w5Full := queryProjection(t, s5, a, fiveSchedStart+10*60_000, "five-hour")
	if c, f := w5Full.AccountingCycle, w5Full.ForecastSegment; c == nil || !c.Complete ||
		c.StartMS != fiveReqAt || c.PreviousStartMS == nil || *c.PreviousStartMS != fiveOldStart ||
		c.PreviousPeriod == nil || c.PreviousPeriod.StartMS != fiveOldStart || c.PreviousPeriod.EndMS != fiveOldEnd ||
		f == nil || !f.Eligible || f.TransitionKind != "scheduled" || f.UsedPercent != 11 {
		t.Fatalf("codex 5h post-header inspection or full previous_period failed: accounting=%+v forecast=%+v", c, f)
	}
	skip5 := false
	res5Light, err := s5.Query(context.Background(), QueryRequest{
		Accounts:                      []QueryAccount{a},
		NowMS:                         fiveSchedStart + 10*60_000,
		IncludePreviousPeriodEvidence: &skip5,
	})
	if err != nil || len(res5Light.Items) != 1 || len(res5Light.Items[0].Windows) != 1 {
		t.Fatalf("codex 5h light query failed: res=%+v err=%v", res5Light, err)
	}
	w5Light := res5Light.Items[0].Windows[0]
	if w5Light.AccountingCycle == nil || w5Light.AccountingCycle.PreviousPeriod != nil ||
		w5Light.AccountingCycle.StartMS != fiveReqAt ||
		w5Light.AccountingCycle.PreviousStartMS == nil || *w5Light.AccountingCycle.PreviousStartMS != fiveOldStart ||
		w5Light.ForecastSegment == nil || !w5Light.ForecastSegment.Eligible {
		t.Fatalf("codex 5h light query parity failed: %+v", w5Light)
	}
}
