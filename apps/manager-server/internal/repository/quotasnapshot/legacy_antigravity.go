package quotasnapshot

import (
	"context"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

// Bound compatibility work to a short idle transition; do not reinterpret
// arbitrary mid-period changes or search a complete provider window.
const legacyAntigravityIdleShiftMS = int64(15 * 60 * 1000)

func (t *projectionTrack) inLegacyActiveTail(c projectionCycle, at int64) bool {
	return t.selected.Provider == "antigravity" && t.selected.WindowMode == "fixed" && c.State == "active" &&
		c.ScheduledEndMS != nil && at >= *c.ScheduledEndMS && at-*c.ScheduledEndMS < legacyAntigravityIdleShiftMS
}

func (t *projectionTrack) legacyActiveTailGuard(s projectionSample) bool {
	c := t.cycles[0]
	return s.late && t.inLegacyActiveTail(c, s.ObservedAtMS) && confirmedProjectionBoundary(s.AccountQuotaSnapshot, false) &&
		*s.CycleStartMS <= s.ObservedAtMS+t.jitterMS() && *s.DurationSeconds == *c.DurationSeconds
}

// legacyAntigravityPeriod corrects one unfragmented cycle initially opened by
// a sliding 0% poll. The first two distinct non-zero clocks must independently
// confirm the same later boundary; every remaining attached row is then checked
// against it. Missing boundaries, refills and conflicting samples are left to
// the normal proof rules. Neither cycle records nor snapshots are rewritten.
func (t *projectionTrack) legacyAntigravityPeriod(ctx context.Context, c projectionCycle, samples, guards []projectionSample, older, newer *projectionCycle) (projectionCycle, []projectionSample, bool) {
	if t.selected.Provider != "antigravity" || t.selected.WindowMode != "fixed" || !validProjectionCycle(c) ||
		c.ActualStartMS != *c.ScheduledStartMS || (c.State != "active" && c.EndReason != "scheduled") {
		return c, samples, false
	}
	start, end := *c.ScheduledStartMS, *c.ScheduledEndMS
	if c.ActualEndMS != nil && *c.ActualEndMS != end {
		return c, samples, false
	}
	var opening, first, second projectionSample
	for _, s := range samples {
		if s.CycleID != c.ID {
			continue
		}
		if s.ObservedAtMS == c.firstObservedMS && !s.late && !s.canonicalized && isProvisionalZeroBoundary(s.AccountQuotaSnapshot) &&
			*s.CycleStartMS == start && *s.CycleEndMS == end && *s.DurationSeconds == *c.DurationSeconds {
			opening = s
		}
		used, ok := projectionUsed(s.AccountQuotaSnapshot)
		if s.late || !ok || used <= 0 || s.ObservedAtMS <= c.firstObservedMS {
			continue
		}
		if first.ID == 0 || s.ObservedAtMS < first.ObservedAtMS {
			if first.ID != 0 && s.ObservedAtMS != first.ObservedAtMS {
				second = first
			}
			first = s
		} else if s.ObservedAtMS > first.ObservedAtMS && (second.ID == 0 || s.ObservedAtMS < second.ObservedAtMS) {
			second = s
		}
	}
	if opening.ID == 0 || first.ID == 0 || second.ID == 0 || !isReliableLifecycleBoundary(first.AccountQuotaSnapshot) ||
		*first.DurationSeconds != *c.DurationSeconds {
		return c, samples, false
	}

	bound := min(legacyAntigravityIdleShiftMS, first.ObservedAtMS-start, end-start-1)
	if c.ActualEndMS != nil {
		bound = min(bound, c.closedObservedMS-end)
	}
	if newer != nil {
		bound = min(bound, newer.ActualStartMS-end)
	}
	if bound <= t.jitterMS() {
		return c, samples, false
	}
	newStart, newEnd := *first.CycleStartMS, *first.CycleEndMS
	if first.canonicalized {
		if newStart != start || newEnd != end || first.ContentHash == "" {
			return c, samples, false
		}
		memoKey := legacyRecoveryKey{snapshotID: first.ID, bound: bound}
		if res, cached := t.legacyRecoveryMemo[memoKey]; cached {
			if !res.ok {
				return c, samples, false
			}
			newStart, newEnd = res.start, res.end
		} else {
			var origAcc string
			var ok bool
			newStart, newEnd, origAcc, ok = model.RecoverCanonicalizedQuotaSnapshotBoundaryContext(ctx, first.AccountQuotaSnapshot, bound, false)
			if ctx.Err() != nil {
				return c, samples, false
			}
			if t.legacyRecoveryMemo == nil {
				t.legacyRecoveryMemo = make(map[legacyRecoveryKey]legacyRecoveryResult)
			}
			t.legacyRecoveryMemo[memoKey] = legacyRecoveryResult{start: newStart, end: newEnd, acc: origAcc, ok: ok}
			if !ok {
				return c, samples, false
			}
		}
	}
	if shift := newStart - start; shift <= t.jitterMS() || shift > bound || newEnd-end != shift ||
		newStart <= opening.ObservedAtMS || newStart < t.query.ValidFromMS ||
		(t.query.ValidUntilMS > 0 && newEnd > t.query.ValidUntilMS) ||
		(older != nil && (older.ActualEndMS == nil || *older.ActualEndMS > start)) {
		return c, samples, false
	}
	// A scoped positive reading in the discarded prefix contradicts the
	// claim that the opening zero represented an idle window.
	for _, guard := range guards {
		if guard.late && guard.ObservedAtMS < newStart && t.lateBelongsTo(guard, c) {
			if used, ok := projectionUsed(guard.AccountQuotaSnapshot); ok && used > 0 {
				return c, samples, false
			}
		}
	}

	// Verify the candidate against the original content before using it. The
	// recovered construction uses a uniform whole-second shift (provider times).
	fixed := make([]projectionSample, 0, len(samples)-1)
	accuracy := "exact"
	for _, s := range samples {
		if s.CycleID != c.ID {
			if s.CycleID == 0 && s.late && (s.ObservedAtMS < newStart || s.ObservedAtMS >= newEnd) {
				continue
			}
			fixed = append(fixed, s)
			continue
		}
		if s.ID == opening.ID {
			continue
		}
		if s.late || !isReliableLifecycleBoundary(s.AccountQuotaSnapshot) || s.WindowMode != "fixed" ||
			*s.DurationSeconds != *c.DurationSeconds || s.ObservedAtMS < newStart || s.ObservedAtMS >= newEnd {
			return c, samples, false
		}
		if s.canonicalized {
			if *s.CycleStartMS != start || *s.CycleEndMS != end {
				return c, samples, false
			}
			s.CycleStartMS, s.CycleEndMS = &newStart, &newEnd
			if model.QuotaSnapshotContentHash(s.AccountQuotaSnapshot) != s.ContentHash {
				if s.BoundaryAccuracy == "exact" {
					s.BoundaryAccuracy = "derived"
				}
				if model.QuotaSnapshotContentHash(s.AccountQuotaSnapshot) != s.ContentHash {
					return c, samples, false
				}
			}
			s.canonicalized = false
		}
		if absInt64(*s.CycleStartMS-newStart) > t.jitterMS() || absInt64(*s.CycleEndMS-newEnd) > t.jitterMS() {
			return c, samples, false
		}
		if s.BoundaryAccuracy == "derived" {
			accuracy = "derived"
		}
		fixed = append(fixed, s)
	}
	c.ScheduledStartMS, c.ScheduledEndMS = &newStart, &newEnd
	c.ActualStartMS, c.firstObservedMS = newStart, first.ObservedAtMS
	c.BoundaryAccuracy = accuracy
	if c.ActualEndMS != nil {
		c.ActualEndMS = &newEnd
	}
	return c, fixed, true
}

func adjacentProjectionCycle(cycles []projectionCycle, i int) *projectionCycle {
	if i < 0 || i >= len(cycles) {
		return nil
	}
	return &cycles[i]
}
