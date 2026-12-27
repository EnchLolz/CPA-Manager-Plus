package quotasnapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func requireDisplayPeriod(t *testing.T, w Window, start, end, scheduledStart, scheduledEnd int64, reason, accuracy string, refills int) {
	t.Helper()
	c := w.AccountingCycle
	if c == nil || c.PreviousPeriod == nil {
		t.Fatalf("missing previous period: accounting=%+v current=%+v legacy previous=%+v", c, w.CurrentCycle, w.PreviousCycle)
	}
	p := c.PreviousPeriod
	if p.StartMS != start || p.EndMS != end || p.EndMS > c.StartMS || p.ScheduledStartMS == nil || *p.ScheduledStartMS != scheduledStart ||
		p.ScheduledEndMS == nil || *p.ScheduledEndMS != scheduledEnd || p.EndReason != reason || p.BoundaryAccuracy != accuracy || p.RefillCount != refills {
		t.Fatalf("previous=%+v, accounting=%+v; want [%d,%d) %s %s refills=%d", p, c, start, end, reason, accuracy, refills)
	}
}

func TestPreviousPeriodScheduledIdleGap(t *testing.T) {
	for _, tc := range []struct {
		provider, id, kind, scope string
		duration, gapSeconds      int64
	}{
		{"antigravity", "gemini-models:gemini-models-5h", "five_hour", "gemini", 5 * 3600, 18639},
		{"antigravity", "claude-models:claude-models-weekly", "weekly", "claude", 7 * 24 * 3600, 4468},
		{"claude", "five-hour", "five_hour", "", 5 * 3600, 43*3600 + 20*60},
		{"claude", "seven-day", "weekly", "", 7 * 24 * 3600, 0},
	} {
		t.Run(tc.id, func(t *testing.T) {
			oldStart := projectionTestBase
			oldEnd := oldStart + tc.duration*1000
			start := oldEnd + tc.gapSeconds*1000
			now := start + tc.duration*1000 + projectionTestHour
			s := newQuotaSnapshotTestService(t, now)
			a := projectionTestAccount(tc.provider)
			writeProjectionObservation(t, s, a, tc.id, tc.kind, tc.scope, "api_query", "exact", oldStart+60_000, oldStart, tc.duration, float64Pointer(60))
			at := start + 60_000
			writeProjectionObservation(t, s, a, tc.id, tc.kind, tc.scope, "api_query", "exact", at, start, tc.duration, float64Pointer(5))
			w := queryProjection(t, s, a, now, tc.id)
			requireDisplayPeriod(t, w, oldStart, oldEnd, oldStart, oldEnd, "scheduled", "exact", 0)
			c, f := w.AccountingCycle, w.ForecastSegment
			if !w.Stale || c.StartMS != start || c.EndMS != start+tc.duration*1000 || !c.Complete || c.RefillCount != 0 ||
				f == nil || f.Eligible || f.Reason != "inactive_or_outside_period" || f.ObservedAtMS != at || f.BaselineObservedAtMS != start {
				t.Fatalf("legacy projection changed: accounting=%+v forecast=%+v stale=%t", c, f, w.Stale)
			}
			if tc.gapSeconds == 0 {
				if c.PreviousStartMS == nil || c.PreviousEndMS == nil || *c.PreviousStartMS != c.PreviousPeriod.StartMS || *c.PreviousEndMS != c.PreviousPeriod.EndMS {
					t.Fatalf("prior forecast geometry disagrees: %+v", c)
				}
			} else if c.PreviousStartMS != nil || c.PreviousEndMS != nil {
				t.Fatalf("display-only history changed forecast fallback: %+v", c)
			}
		})
	}
}

func TestPreviousPeriodClaudeRefillOwnershipAfterExpiry(t *testing.T) {
	const duration = int64(7 * 24 * 3600)
	const id = "seven-day"
	start := projectionTestBase + duration*1000
	end := start + duration*1000
	s := newQuotaSnapshotTestService(t, end+duration*1000)
	a := projectionTestAccount("claude")
	write := func(at, scheduled int64, used float64) {
		writeProjectionObservation(t, s, a, id, "weekly", "", "api_query", "exact", at, scheduled, duration, &used)
	}
	write(projectionTestBase+projectionTestHour, projectionTestBase, 45)
	write(start+projectionTestHour, start, 60)
	refillAt := start + 2*projectionTestHour
	write(refillAt, start, 5)
	w := queryProjection(t, s, a, end+1, id)
	requireDisplayPeriod(t, w, projectionTestBase, start, projectionTestBase, start, "scheduled", "exact", 0)
	if c := w.AccountingCycle; c.RefillCount != 1 || c.StartMS != start || c.LastRefillAtMS == nil || *c.LastRefillAtMS != refillAt || !w.Stale {
		t.Fatalf("current refill assigned to wrong period: %+v", c)
	}
	write(end+projectionTestHour, end, 10)
	w = queryProjection(t, s, a, end+projectionTestHour, id)
	requireDisplayPeriod(t, w, start, end, start, end, "scheduled", "exact", 1)
	if c := w.AccountingCycle; c.RefillCount != 0 || c.PreviousStartMS != nil || c.PreviousEndMS != nil {
		t.Fatalf("prior refill assigned to forecast or current: %+v", c)
	}
}

func TestPreviousPeriodSameExpiryIsNotPrior(t *testing.T) {
	const duration = int64(7 * 24 * 3600)
	const id = "gemini-models:gemini-models-weekly"
	start := projectionTestBase
	end := start + duration*1000
	s := newQuotaSnapshotTestService(t, end)
	a := projectionTestAccount("antigravity")
	for i, used := range []float64{51, 0.9} {
		writeProjectionObservation(t, s, a, id, "weekly", "gemini", "api_query", "exact", start+int64(i+1)*projectionTestHour, start, duration, &used)
	}
	w := queryProjection(t, s, a, end, id)
	if c := w.AccountingCycle; c == nil || c.RefillCount != 1 || c.PreviousPeriod != nil || w.PreviousCycle == nil {
		t.Fatalf("same-expiry fragment was lost or treated as prior: %+v", w)
	}
}

func TestPreviousPeriodModeBarrierOutsideProjectionChain(t *testing.T) {
	const duration = int64(5 * 3600)
	const id = "five-hour"
	aStart := projectionTestBase
	aEnd := aStart + duration*1000
	cStart := aEnd + 5*60_000
	bStart := cStart + 10*60_000
	barrierAt, selectedAt := bStart+60_000, bStart+120_000
	for _, barrier := range []bool{false, true} {
		name := "without_barrier"
		if barrier {
			name = "with_barrier"
		}
		t.Run(name, func(t *testing.T) {
			s := newQuotaSnapshotTestService(t, selectedAt)
			a := projectionTestAccount("claude")
			writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "exact", aStart+60_000, aStart, duration, float64Pointer(50))
			if barrier {
				writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "exact", bStart+1000, bStart, duration, float64Pointer(8))
				if _, err := s.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
					Provider: a.Provider, Account: a.Account, Windows: []WindowInput{{
						ProviderWindowID: id, WindowKind: "five_hour", ModelScopeKind: "all", WindowMode: "rolling",
						Source: "api_query", ObservedAtMS: barrierAt, BoundaryAccuracy: "estimated",
						DurationSeconds: new(int64(duration)), UsedPercent: float64Pointer(9),
					}},
				}}}); err != nil {
					t.Fatalf("write rolling mode: %v", err)
				}
			}
			writeProjectionObservation(t, s, a, id, "five_hour", "", "api_query", "exact", selectedAt, cStart, duration, float64Pointer(10))
			w := queryProjection(t, s, a, selectedAt, id)
			if !barrier {
				requireDisplayPeriod(t, w, aStart, aEnd, aStart, aEnd, "scheduled", "exact", 0)
				return
			}
			var storedStart, storedEnd int64
			if err := s.store.SQLDB().QueryRow(`select actual_start_ms, actual_end_ms from account_quota_cycles
				where end_reason = 'mode_changed' and activation_id =
				(select activation_id from account_quota_cycles where state = 'active')`).Scan(&storedStart, &storedEnd); err != nil ||
				storedStart != bStart || storedEnd != barrierAt {
				t.Fatalf("fixture did not persist out-of-chain barrier: %d..%d, %v", storedStart, storedEnd, err)
			}
			if c := w.AccountingCycle; c == nil || c.StartMS != cStart || !c.Complete || c.PreviousPeriod != nil {
				t.Fatalf("previous period crossed a mode barrier outside the chain: %+v", c)
			}
			// Move only the barrier end beyond the selected observation. The
			// same bounded cycle chain and witnesses must now prove history.
			if _, err := s.store.SQLDB().Exec(`update account_quota_cycles set actual_end_ms = ? where end_reason = 'mode_changed'`, selectedAt+1); err != nil {
				t.Fatalf("move barrier beyond observation: %v", err)
			}
			requireDisplayPeriod(t, queryProjection(t, s, a, selectedAt, id), aStart, aEnd, aStart, aEnd, "scheduled", "exact", 0)
		})
	}
}

func TestPreviousPeriodCodexChangedExpiry(t *testing.T) {
	const duration = codexFiveHourSeconds
	oldStart := projectionTestBase
	oldEnd := oldStart + duration*1000
	for _, tc := range []struct {
		name           string
		gap, startSkew int64
	}{
		{"early with 233-second gap", 233_000, 0},
		{"request starts 8155ms before scheduled boundary", 0, 8155},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closedAt := oldStart + 2*projectionTestHour
			at := closedAt + tc.gap
			s := newQuotaSnapshotTestService(t, oldEnd+projectionTestHour)
			a := QueryAccount{RowKey: "codex", Provider: "codex", Account: quotaSnapshotTestAccount()}
			writeCodexFiveHourHeader(t, s, oldStart+60_000, oldStart, 80, nil)
			if tc.gap > 0 {
				// Passive zero can close the old window, but cannot start the next one.
				writeCodexInspectionWindows(t, s, closedAt, codexInspectionWindow("five-hour", closedAt, duration, 0, nil))
			}
			writeCodexFiveHourHeader(t, s, at, at+tc.startSkew, 0, nil)
			writeCodexFiveHourHeader(t, s, at+60_000, at+tc.startSkew, 3, nil)
			w := queryProjection(t, s, a, at+60_000, "five-hour")
			requireDisplayPeriod(t, w, oldStart, closedAt, oldStart, oldEnd, "early_reset", "derived", 0)
			if c := w.AccountingCycle; c.StartMS != at || c.PreviousStartMS != nil || c.PreviousEndMS != nil {
				t.Fatalf("reset filled gap or changed forecast fallback: %+v", c)
			}
		})
	}
}

func TestPreviousPeriodCodexWeeklyLateFirstHeader(t *testing.T) {
	const duration = codexWeekSeconds
	const id = "weekly"
	oldStart := projectionTestBase
	start := oldStart + duration*1000
	firstAt, idleAt, selectedAt := start+30_000, start+45_000, start+120_000
	s := newQuotaSnapshotTestService(t, selectedAt)
	a := QueryAccount{RowKey: "codex", Provider: "codex", Account: quotaSnapshotTestAccount()}
	writeCodexInspectionWindows(t, s, oldStart+60_000, codexInspectionWindow(id, oldStart, duration, 60, nil))
	// The newer passive zero closes the old period but does not open the next.
	writeCodexInspectionWindows(t, s, idleAt, codexInspectionWindow(id, start, duration, 0, new(float64(duration))))
	if err := s.WriteUsageEvents(context.Background(), []usage.Event{{
		TimestampMS: firstAt, Provider: "codex", Model: "gpt-5.6-sol", AnalyticsModel: "gpt-5.6-sol",
		AuthFileSnapshot: a.Account.AuthFileSnapshot, AuthProviderSnapshot: "codex", AuthIndex: a.Account.AuthIndex,
		AccountSnapshot: a.Account.AccountSnapshot, RequestID: "codex-weekly-late-first",
		ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
			PlanType: "plus", Secondary: &usage.HeaderQuotaWindow{
				UsedPercent: float64Pointer(3), ResetAtMS: start + duration*1000, WindowMinutes: float64Pointer(10080),
			},
		}},
	}}); err != nil {
		t.Fatalf("write weekly header: %v", err)
	}
	writeCodexInspectionWindows(t, s, selectedAt, codexInspectionWindow(id, start, duration, 5, nil))
	w := queryProjection(t, s, a, selectedAt, id)
	db := s.store.SQLDB()
	var cycleID, applied, observed int64
	if err := db.QueryRow(`select c.id, o.lifecycle_applied, o.observed_at_ms from account_quota_cycles c
		join account_quota_observations o on o.id = c.first_observation_id
		join account_quota_snapshots s on s.cycle_id = c.id and s.observation_id = o.id
		where c.state = 'active' and s.provider_window_id = 'weekly' and o.source = 'response_header'`).
		Scan(&cycleID, &applied, &observed); err != nil || applied != 0 || observed != firstAt {
		t.Fatalf("fixture did not set a late first observation: cycle=%d applied=%d at=%d err=%v", cycleID, applied, observed, err)
	}
	requireDisplayPeriod(t, w, oldStart, start, oldStart, start, "scheduled", "exact", 0)

	// Same timestamp and geometry are not enough if the historical header is
	// not the exact observation linked by the cycle.
	if _, err := db.Exec(`update account_quota_cycles set first_observation_id = (
		select id from account_quota_observations where observed_at_ms = ? and source = 'inspection'
	) where id = ?`, idleAt, cycleID); err != nil {
		t.Fatalf("unlink late first snapshot: %v", err)
	}
	if _, err := db.Exec(`update account_quota_observations set observed_at_ms = ?
		where observed_at_ms = ? and source = 'inspection'`, firstAt, idleAt); err != nil {
		t.Fatalf("align unlinked observation clock: %v", err)
	}
	if c := queryProjection(t, s, a, selectedAt, id).AccountingCycle; c == nil || c.PreviousPeriod != nil {
		t.Fatalf("unlinked historical header established history: %+v", c)
	}
}

func TestPreviousPeriodDoesNotDeriveFromExpiredSingleSnapshot(t *testing.T) {
	const duration = int64(5 * 3600)
	start := projectionTestBase
	at := start + duration*1000 + 1000
	s := newQuotaSnapshotTestService(t, at)
	a := projectionTestAccount("claude")
	writeProjectionObservation(t, s, a, "five-hour", "five_hour", "", "api_query", "exact", at, start, duration, float64Pointer(55))
	w := queryProjection(t, s, a, at, "five-hour")
	if c := w.AccountingCycle; c != nil && c.PreviousPeriod != nil {
		t.Fatalf("expired observation manufactured a previous period: %+v", c)
	}
}

func TestPreviousPeriodCompactsBusyClaudeHeaders(t *testing.T) {
	const duration = int64(7 * 24 * 3600)
	const id = "seven-day"
	oldEnd := projectionTestBase + duration*1000
	start := oldEnd + projectionTestHour
	at := start + projectionTestHour
	s := newQuotaSnapshotTestService(t, at)
	a := projectionTestAccount("claude")
	write := func(at, start int64, used float64) {
		writeProjectionObservation(t, s, a, id, "weekly", "", "response_header", "derived", at, start, duration, &used)
	}
	// Both sides of a real refill are long monotone runs; the prior period
	// is outside the forecast partition because the actual periods are disjoint.
	for i := int64(1); i <= 2050; i++ {
		used := 20 + float64(i)/100
		if i > 1025 {
			used = float64(i-1025) / 100
		}
		write(projectionTestBase+i*60_000, projectionTestBase, used)
	}
	write(at, start, 11)
	w := queryProjection(t, s, a, at, id)
	requireDisplayPeriod(t, w, projectionTestBase, oldEnd, projectionTestBase, oldEnd, "scheduled", "derived", 1)
	if c, f := w.AccountingCycle, w.ForecastSegment; !c.Complete || c.RefillCount != 0 || c.PreviousStartMS != nil ||
		c.PreviousEndMS != nil || f == nil || !f.Eligible || f.BaselineObservedAtMS != start || f.UsedPercent != 11 {
		t.Fatalf("compacted display evidence affected forecast: accounting=%+v forecast=%+v", c, f)
	}
	// The cutoff must retain the real neighbor at 25%; otherwise the late
	// 23% sample is simply monotone between the compacted endpoints 20%/30%.
	guardAt := projectionTestBase + 500*60_000 + 30_000
	write(guardAt, projectionTestBase, 23)
	var unattached bool
	if err := s.store.SQLDB().QueryRow(`select cycle_id is null and activation_id is null from account_quota_snapshots
		where observed_at_ms = ?`, guardAt).Scan(&unattached); err != nil || !unattached {
		t.Fatalf("fixture did not store an unattached late guard: %v, %v", unattached, err)
	}
	if c := queryProjection(t, s, a, at, id).AccountingCycle; c == nil || c.PreviousPeriod != nil {
		t.Fatalf("SQL compaction hid a late conflict: %+v", c)
	}

	// An otherwise monotone attached reading with unknown timing must still
	// reach the proof rather than being swallowed by its reliable neighbors.
	db := s.store.SQLDB()
	if _, err := db.Exec(`delete from account_quota_snapshots where observed_at_ms = ?`, guardAt); err != nil {
		t.Fatalf("remove late guard from fixture: %v", err)
	}
	if _, err := db.Exec(`update account_quota_snapshots set boundary_accuracy = 'unknown' where observed_at_ms = ?`,
		projectionTestBase+500*60_000); err != nil {
		t.Fatalf("seed unknown attached reading: %v", err)
	}
	if c := queryProjection(t, s, a, at, id).AccountingCycle; c == nil || c.PreviousPeriod != nil {
		t.Fatalf("SQL compaction hid unknown attached timing: %+v", c)
	}
}

func TestPreviousPeriodBudgetDoesNotChangeForecastFallback(t *testing.T) {
	const duration = int64(7 * 24 * 3600)
	const id = "seven-day"
	oldEnd := projectionTestBase + duration*1000
	start := oldEnd + projectionTestHour
	at := start + projectionTestHour
	s := newQuotaSnapshotTestService(t, at)
	a := projectionTestAccount("claude")
	writeOld := func(i int64) {
		used := float64(i) / 100
		writeProjectionObservation(t, s, a, id, "weekly", "", "api_query", "exact", projectionTestBase+i*60_000, projectionTestBase, duration, &used)
	}
	for i := int64(1); i <= 2048; i++ {
		writeOld(i)
	}
	writeProjectionObservation(t, s, a, id, "weekly", "", "response_header", "derived", at, start, duration, float64Pointer(11))
	w := queryProjection(t, s, a, at, id)
	c, f := w.AccountingCycle, w.ForecastSegment
	if c == nil || c.PreviousPeriod != nil || !c.Complete || c.RefillCount != 0 || c.PreviousStartMS != nil ||
		c.PreviousEndMS != nil || f == nil || !f.Eligible || f.BaselineObservedAtMS != start || f.UsedPercent != 11 {
		t.Fatalf("history exhaustion affected forecast outside its previous partition: accounting=%+v forecast=%+v", c, f)
	}
	// Exactly the track budget across the two fragments succeeds. Removing
	// a middle row leaves the evidence and forecast otherwise unchanged.
	if _, err := s.store.SQLDB().Exec(`delete from account_quota_snapshots where observed_at_ms = ?`, projectionTestBase+1000*60_000); err != nil {
		t.Fatalf("trim one history sample: %v", err)
	}
	requireDisplayPeriod(t, queryProjection(t, s, a, at, id), projectionTestBase, oldEnd, projectionTestBase, oldEnd, "scheduled", "exact", 0)
}

func TestPreviousPeriodJSONContract(t *testing.T) {
	cycle := model.AccountQuotaAccountingCycle{StartMS: 5, EndMS: 10, Complete: true}
	before, err := json.Marshal(cycle)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(before, []byte("previous_period")) {
		t.Fatalf("empty previous period was serialized: %s", before)
	}
	cycle.PreviousPeriod = &model.AccountQuotaPreviousPeriod{StartMS: 1, EndMS: 4, EndReason: "provider_reset", BoundaryAccuracy: "derived"}
	after, err := json.Marshal(cycle)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"start_ms":5,"end_ms":10,"refill_count":0,"complete":true,"previous_period":{"start_ms":1,"end_ms":4,"end_reason":"provider_reset","boundary_accuracy":"derived","refill_count":0}}`
	if string(after) != want {
		t.Fatalf("wire format = %s, want %s", after, want)
	}
}
