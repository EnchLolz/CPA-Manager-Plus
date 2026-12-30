package quotasnapshot

import (
	"context"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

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

func TestSamplesHaveCounterDiscontinuityParityAndScaling(t *testing.T) {
	ptr := func(v int64) *int64 { return &v }
	refCheck := func(in []cycleCounterSample) bool {
		samples := append([]cycleCounterSample(nil), in...)
		for i := range samples {
			for j := range samples {
				if i == j {
					continue
				}
				if samples[i].observedAtMS <= samples[j].observedAtMS {
					if quotaCounterDiscontinuity(samples[i].usedPercent, samples[j].usedPercent) ||
						quotaLowUsageBoundaryResetValues(
							samples[i].usedPercent, samples[j].usedPercent,
							samples[i].cycleStartMS, samples[i].cycleEndMS, samples[i].durationSeconds, samples[i].boundaryAccuracy,
							samples[j].cycleStartMS, samples[j].cycleEndMS, samples[j].durationSeconds, samples[j].boundaryAccuracy,
						) {
						return true
					}
				}
			}
		}
		return false
	}

	dur := int64(5 * 3600)
	base := int64(1_798_000_000_000)
	// Deterministic fuzz parity across distinct geometries, same-ms ties, accuracy levels, varying spans, nil pointers, and negative readings.
	rng := rand.New(rand.NewPCG(42, 99))
	accs := []string{"exact", "derived", "estimated", ""}
	for trial := range 120 {
		n := 2 + rng.IntN(24)
		samples := make([]cycleCounterSample, 0, n)
		for k := range n {
			ts := base + int64(rng.IntN(6))*1000
			s := base + int64(rng.IntN(8))*40_000
			span := dur*1000 + int64(rng.IntN(5)-2)*30_000
			u := float64(rng.IntN(45)-2) / 10.0
			sample := cycleCounterSample{
				id:               int64(k + 1),
				observedAtMS:     ts,
				usedPercent:      u,
				boundaryAccuracy: accs[rng.IntN(len(accs))],
			}
			if rng.IntN(6) != 0 {
				sample.cycleStartMS = ptr(s)
				sample.cycleEndMS = ptr(s + span)
				sample.durationSeconds = ptr(dur)
			}
			samples = append(samples, sample)
		}
		want := refCheck(samples)
		got, err := samplesHaveCounterDiscontinuity(context.Background(), append([]cycleCounterSample(nil), samples...))
		if err != nil {
			t.Fatalf("trial %d unexpected err: %v", trial, err)
		}
		if got != want {
			t.Fatalf("trial %d parity mismatch: got=%v want=%v samples=%+v", trial, got, want, samples)
		}
	}

	// Adversarial scaling: 5,000 samples with distinct geometries all at 1.0%, plus 5,000 alternating 2.0%/1.0% with non-matching shifts.
	uniform := make([]cycleCounterSample, 5000)
	alternating := make([]cycleCounterSample, 5000)
	for k := range 5000 {
		s := base + int64(k)*1_000
		e := s + dur*1000
		uniform[k] = cycleCounterSample{
			id: int64(k + 1), observedAtMS: base + int64(k)*100, usedPercent: 1.0,
			cycleStartMS: ptr(s), cycleEndMS: ptr(e), durationSeconds: ptr(dur), boundaryAccuracy: "exact",
		}
		// Reverse start order so nextStart < priorStart (never shifts forward by > 60s), alternating 2.0% and 1.0%.
		revS := base + int64(5000-k)*70_000
		revE := revS + dur*1000
		u := 1.0
		if k%2 == 0 {
			u = 2.0
		}
		alternating[k] = cycleCounterSample{
			id: int64(k + 1), observedAtMS: base + int64(k)*100, usedPercent: u,
			cycleStartMS: ptr(revS), cycleEndMS: ptr(revE), durationSeconds: ptr(dur), boundaryAccuracy: "exact",
		}
	}
	// Adversarial multi-span split-witness case: for each of 1,500 distinct spans S in [D, D+50s],
	// seed two 2% priors: A starts early enough (S_A < N-J) but ends too early (S_A+S < N+J),
	// while B ends late enough (S_B+S > N+J) but starts too late (S_B >= N-J). Follow with 3,000
	// 1% queries at N across the same span range. Neither prior satisfies both bounds jointly,
	// defeating independent minStart/maxEnd summaries and verifying the joint 2D range tree bound.
	targetN := base + 10*dur*1000
	const distinctSpans = 1500
	splitWitness := make([]cycleCounterSample, 0, distinctSpans*2+3000)
	nextID := int64(1)
	for k := range distinctSpans {
		span := dur*1000 + int64(k)*30 // distinct spans in [D, D+45_000]
		startA := targetN + quotaBoundaryJitterMS - span - 1
		splitWitness = append(splitWitness, cycleCounterSample{
			id: nextID, observedAtMS: base + nextID*10, usedPercent: 2.0,
			cycleStartMS: ptr(startA), cycleEndMS: ptr(startA + span), durationSeconds: ptr(dur), boundaryAccuracy: "exact",
		})
		nextID++
		startB := targetN - quotaBoundaryJitterMS/2
		splitWitness = append(splitWitness, cycleCounterSample{
			id: nextID, observedAtMS: base + nextID*10, usedPercent: 2.0,
			cycleStartMS: ptr(startB), cycleEndMS: ptr(startB + span), durationSeconds: ptr(dur), boundaryAccuracy: "exact",
		})
		nextID++
	}
	for k := range 3000 {
		span := dur*1000 + int64(k%distinctSpans)*30
		splitWitness = append(splitWitness, cycleCounterSample{
			id: nextID, observedAtMS: base + nextID*10, usedPercent: 1.0,
			cycleStartMS: ptr(targetN), cycleEndMS: ptr(targetN + span), durationSeconds: ptr(dur), boundaryAccuracy: "exact",
		})
		nextID++
	}
	start := time.Now()
	gotUniform, err := samplesHaveCounterDiscontinuity(context.Background(), uniform)
	if err != nil || gotUniform {
		t.Fatalf("uniform 5k samples: got=%v err=%v", gotUniform, err)
	}
	gotAlt, err := samplesHaveCounterDiscontinuity(context.Background(), alternating)
	if err != nil || gotAlt {
		t.Fatalf("alternating 5k samples: got=%v err=%v", gotAlt, err)
	}
	gotSplit, err := samplesHaveCounterDiscontinuity(context.Background(), splitWitness)
	if err != nil || gotSplit {
		t.Fatalf("split-witness 6k samples: got=%v err=%v", gotSplit, err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("16k adversarial discontinuity checks took too long: %v", elapsed)
	}
	// Flip one split-witness prior by +2ms so it genuinely satisfies both bounds jointly and must return true.
	splitWitnessPositive := append([]cycleCounterSample(nil), splitWitness...)
	hitStart := targetN + quotaBoundaryJitterMS - (dur * 1000) + 1
	splitWitnessPositive[0].cycleStartMS = ptr(hitStart)
	splitWitnessPositive[0].cycleEndMS = ptr(hitStart + dur*1000)
	if got, err := samplesHaveCounterDiscontinuity(context.Background(), splitWitnessPositive); err != nil || !got {
		t.Fatalf("positive split-witness should detect reset: got=%v err=%v", got, err)
	}
}
