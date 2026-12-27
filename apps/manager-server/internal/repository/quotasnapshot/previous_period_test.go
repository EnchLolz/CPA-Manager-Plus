package quotasnapshot

import (
	"reflect"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

func historyTestCycle(id, start, durationMS int64) projectionCycle {
	end, duration := start+durationMS, durationMS/1000
	return projectionCycle{AccountQuotaCycle: model.AccountQuotaCycle{
		ID: id, State: "active", ActualStartMS: start, ScheduledStartMS: &start, ScheduledEndMS: &end,
		DurationSeconds: &duration, BoundaryAccuracy: "exact",
	}, firstObservedMS: start + 1000}
}

func closeHistoryTestCycle(c *projectionCycle, at, observed int64, reason string) {
	c.ActualEndMS, c.closedObservedMS, c.State, c.EndReason = &at, observed, "closed", reason
}

func TestPreviousPeriodPlanDoesNotRepartitionForecast(t *testing.T) {
	const start, duration = int64(1_000_000), int64(18_000_000)
	old := historyTestCycle(1, start, duration)
	current := historyTestCycle(2, start+duration+18_639_000, duration)
	closeHistoryTestCycle(&old, *old.ScheduledEndMS, current.firstObservedMS, "scheduled")
	track := projectionTrack{
		query:    QuotaProjectionQuery{CurrentCycleID: current.ID, CurrentEndMS: *current.ScheduledEndMS},
		selected: model.AccountQuotaSnapshot{ID: 1, Provider: "claude", CycleID: current.ID, ObservedAtMS: current.firstObservedMS},
		cycles:   []projectionCycle{current, old},
	}
	track.partitionCycles()
	before := track
	accounting := &model.AccountQuotaAccountingCycle{StartMS: current.ActualStartMS, EndMS: *current.ScheduledEndMS, Complete: true}
	h := track.planPreviousPeriod(accounting)
	if h.currentCount != 1 || h.through != 2 || h.period.StartMS != old.ActualStartMS || h.period.EndMS != *old.ActualEndMS {
		t.Fatalf("wrong history plan: %+v", h)
	}
	if track.previousCount != 0 || !reflect.DeepEqual(before, track) || accounting.PreviousStartMS != nil || accounting.PreviousEndMS != nil {
		t.Fatalf("history promoted previous cycle into forecast sample budget: %+v", track)
	}
	for _, tc := range []struct {
		name   string
		change func(*projectionTrack, *model.AccountQuotaAccountingCycle)
	}{
		{"overlap by one millisecond", func(_ *projectionTrack, c *model.AccountQuotaAccountingCycle) { c.StartMS = *old.ActualEndMS - 1 }},
		{"lineage era cuts actual period", func(t *projectionTrack, _ *model.AccountQuotaAccountingCycle) { t.query.ValidFromMS = start + 1 }},
		{"closure witness missing", func(t *projectionTrack, _ *model.AccountQuotaAccountingCycle) { t.cycles[1].closedObservedMS = 0 }},
		{"mode changed", func(t *projectionTrack, _ *model.AccountQuotaAccountingCycle) { t.cycles[1].EndReason = "mode_changed" }},
		{"unknown geometry", func(t *projectionTrack, _ *model.AccountQuotaAccountingCycle) {
			t.cycles[1].BoundaryAccuracy = "unknown"
		}},
		{"old forecast interval differs", func(_ *projectionTrack, c *model.AccountQuotaAccountingCycle) {
			value := start + 1
			c.PreviousStartMS = &value
		}},
		{"same start reordered head", func(t *projectionTrack, _ *model.AccountQuotaAccountingCycle) { t.currentCount = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copyTrack, copyAccounting := track, *accounting
			copyTrack.cycles = append([]projectionCycle(nil), track.cycles...)
			tc.change(&copyTrack, &copyAccounting)
			if h := copyTrack.planPreviousPeriod(&copyAccounting); h.through != 0 {
				t.Fatalf("expected unproved history to be absent: %+v", h)
			}
		})
	}
}

func TestPreviousPeriodTruncatedPreviousRefillChain(t *testing.T) {
	const start, duration = int64(1_000_000), int64(18_000_000)
	current := historyTestCycle(projectionCycleLimit+10, start+duration, duration)
	track := projectionTrack{
		query:    QuotaProjectionQuery{CurrentCycleID: current.ID, CurrentEndMS: *current.ScheduledEndMS},
		selected: model.AccountQuotaSnapshot{ID: 1, Provider: "claude", CycleID: current.ID, ObservedAtMS: current.firstObservedMS},
		cycles:   []projectionCycle{current},
	}
	for i := projectionCycleLimit - 1; i >= 0; i-- {
		older := historyTestCycle(int64(i+1), start, duration)
		older.ActualStartMS += int64(i) * 60_000
		older.firstObservedMS += int64(i) * 60_000
		if i == projectionCycleLimit-1 {
			closeHistoryTestCycle(&older, *older.ScheduledEndMS, current.firstObservedMS, "scheduled")
		} else {
			closeHistoryTestCycle(&older, track.cycles[len(track.cycles)-1].ActualStartMS, track.cycles[len(track.cycles)-1].firstObservedMS, "early_reset")
		}
		track.cycles = append(track.cycles, older)
	}
	track.partitionCycles()
	if track.currentCount != 1 || !track.previousIncomplete {
		t.Fatalf("fixture did not exercise forecast's truncated previous group: %+v", track)
	}
	c := &model.AccountQuotaAccountingCycle{StartMS: current.ActualStartMS, EndMS: *current.ScheduledEndMS, Complete: true}
	if h := track.planPreviousPeriod(c); h.through != 0 {
		t.Fatalf("truncated previous group published a partial period: %+v", h)
	}
}
