package quotasnapshot

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

const (
	// Display history gets its own evidence budget. It must never add a single
	// row to the samples or late guards used for accounting and forecasting.
	previousPeriodSampleLimit = 2048 // total across both natural periods
	previousPeriodLateLimit   = 128
	historySampleRequestWidth = 9
)

type previousPeriodTrack struct {
	currentCount, through int // indexes in the existing bounded cycle chain
	period                model.AccountQuotaPreviousPeriod
	samples, guards       []projectionSample
	exhausted             bool
}

func (r *repository) projectPreviousPeriods(ctx context.Context, tracks []projectionTrack, projections map[QuotaProjectionQuery]QuotaProjection) error {
	history := make([]previousPeriodTrack, len(tracks))
	for i := range tracks {
		t := &tracks[i]
		history[i] = t.planPreviousPeriod(projections[t.query].Accounting)
	}
	if err := r.rejectPreviousPeriodsAcrossModeChange(ctx, tracks, history); err != nil {
		return err
	}
	if err := r.loadPreviousPeriodGuards(ctx, tracks, history); err != nil {
		return err
	}
	if err := r.loadPreviousPeriodSamples(ctx, tracks, history); err != nil {
		return err
	}
	tails, err := r.loadLegacyAntigravityHistoryTails(ctx, tracks, history)
	if err != nil {
		return err
	}
	for i := range tracks {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, h := &tracks[i], &history[i]
		if h.through == 0 || h.exhausted {
			continue
		}
		p := projections[t.query].Accounting
		t, h = t.withLegacyAntigravityHistory(ctx, h, &tails[i], p)
		if err := ctx.Err(); err != nil {
			return err
		}
		if h.through == 0 {
			continue
		}
		current, previous := t.cycles[:h.currentCount], t.cycles[h.currentCount:h.through]
		if _, ok := t.proveHistoryPeriod(current, h, p.StartMS, p.EndMS); !ok {
			continue
		}
		if refills, ok := t.proveHistoryPeriod(previous, h, h.period.StartMS, h.period.EndMS); ok {
			h.period.RefillCount = refills
			period := h.period
			p.PreviousPeriod = &period
		}
	}
	return nil
}

// Probe only a candidate extension. Keep its evidence and budget out of the
// ordinary history proof, where a stale poll after the deadline is irrelevant.
func (r *repository) loadLegacyAntigravityHistoryTails(ctx context.Context, tracks []projectionTrack, history []previousPeriodTrack) ([]previousPeriodTrack, error) {
	tails := make([]previousPeriodTrack, len(tracks))
	var args []any
	for i := range tracks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t, h := &tracks[i], &history[i]
		j := h.currentCount
		if t.selected.Provider != "antigravity" || h.through-j != 1 || h.exhausted {
			continue
		}
		original := t.cycles[j]
		corrected, _, ok := t.legacyAntigravityPeriod(ctx, original, h.samples, h.guards,
			adjacentProjectionCycle(t.cycles, j+1), adjacentProjectionCycle(t.cycles, j-1))
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !ok || original.ActualEndMS == nil || corrected.ActualEndMS == nil || *corrected.ActualEndMS-*original.ActualEndMS <= 1 {
			continue
		}
		from, through := *original.ActualEndMS+1, *corrected.ActualEndMS-1
		ranges, err := json.Marshal([][2]int64{{from, through}})
		if err != nil {
			return nil, err
		}
		args = append(args, i, t.selected.ID, t.query.WindowID, t.query.ActivationID, original.ID,
			string(ranges), from, through, projectionLateLimit+1)
	}
	if len(args) > 0 {
		if err := r.loadPreviousPeriodSampleWave(ctx, tracks, tails, args, projectionLateLimit); err != nil {
			return nil, err
		}
	}
	return tails, nil
}

// The initial plan bounds the evidence lookup using persisted geometry. After
// checking the observations, re-run all history fences on a read-local copy.
func (t *projectionTrack) withLegacyAntigravityHistory(ctx context.Context, h, tail *previousPeriodTrack, p *model.AccountQuotaAccountingCycle) (*projectionTrack, *previousPeriodTrack) {
	if t.selected.Provider != "antigravity" {
		return t, h
	}
	current, previous := h.currentCount, h.through-h.currentCount
	var corrected *projectionTrack
	samples := h.samples
	apply := func(i int) {
		if ctx.Err() != nil {
			return
		}
		input := samples
		if i == current && len(tail.samples) > 0 {
			input = append(append([]projectionSample(nil), samples...), tail.samples...)
		}
		c, fixed, ok := t.legacyAntigravityPeriod(ctx, t.cycles[i], input, h.guards,
			adjacentProjectionCycle(t.cycles, i+1), adjacentProjectionCycle(t.cycles, i-1))
		if !ok {
			return
		}
		if corrected == nil {
			copy := *t
			copy.cycles = append([]projectionCycle(nil), t.cycles...)
			corrected = &copy
		}
		corrected.cycles[i], samples = c, fixed
	}
	if current == 1 {
		apply(0)
	}
	if previous == 1 && !tail.exhausted {
		apply(current)
	}
	if corrected == nil {
		return t, h
	}
	plan := corrected.planPreviousPeriod(p)
	if plan.currentCount != current || plan.through != h.through {
		return t, &previousPeriodTrack{}
	}
	plan.samples, plan.guards = samples, h.guards
	return corrected, &plan
}

func (t *projectionTrack) planPreviousPeriod(accounting *model.AccountQuotaAccountingCycle) previousPeriodTrack {
	var none previousPeriodTrack
	if accounting == nil || t.currentCount == 0 || len(t.cycles) < 2 || t.cycles[0].State != "active" {
		return none
	}
	currentCount, ok := t.historyGroupEnd(0)
	if !ok || currentCount >= len(t.cycles) || currentCount >= projectionCycleLimit {
		return none
	}
	through, ok := t.historyGroupEnd(currentCount)
	if !ok {
		return none
	}
	oldestCurrent, newestPrevious, oldestPrevious := t.cycles[currentCount-1], t.cycles[currentCount], t.cycles[through-1]
	if !t.historyClosure(newestPrevious) || *newestPrevious.DurationSeconds != *oldestCurrent.DurationSeconds {
		return none
	}
	start, end := oldestPrevious.ActualStartMS, *newestPrevious.ActualEndMS
	if end <= start || end > min(accounting.StartMS, oldestCurrent.ActualStartMS) {
		return none // no clipping, overlap, or extension into an idle gap
	}
	// If this period opened by detection rather than at the provider's
	// scheduled start, require the changed-deadline reset that established it.
	if absInt64(start-*oldestPrevious.ScheduledStartMS) > t.jitterMS() {
		if through >= len(t.cycles) || through >= projectionCycleLimit ||
			!t.historyResetTo(t.cycles[through], oldestPrevious) {
			return none
		}
	}
	accuracy := "derived"
	exactStart := oldestPrevious.BoundaryAccuracy == "exact" && start == *oldestPrevious.ScheduledStartMS
	switch newestPrevious.EndReason {
	case "scheduled":
		if absInt64(end-*newestPrevious.ScheduledEndMS) > t.jitterMS() ||
			*oldestCurrent.ScheduledStartMS < *newestPrevious.ScheduledEndMS-t.jitterMS() {
			return none
		}
		if exactStart && newestPrevious.BoundaryAccuracy == "exact" && end == *newestPrevious.ScheduledEndMS {
			accuracy = "exact"
		}
	case "early_reset", "provider_reset":
		if !t.historyResetTo(newestPrevious, oldestCurrent) {
			return none
		}
		if exactStart && t.selected.Provider == "codex" && oldestCurrent.BoundaryAccuracy == "exact" &&
			end == oldestCurrent.ActualStartMS && end == *oldestCurrent.ScheduledStartMS {
			accuracy = "exact"
		}
	default:
		return none
	}
	// Preserve the old forecast interval verbatim. When the two projections
	// cannot safely agree, absent display history is better than two ranges.
	if (accounting.PreviousStartMS != nil && *accounting.PreviousStartMS != start) ||
		(accounting.PreviousEndMS != nil && *accounting.PreviousEndMS != end) {
		return none
	}
	return previousPeriodTrack{currentCount: currentCount, through: through, period: model.AccountQuotaPreviousPeriod{
		StartMS: start, EndMS: end, EndReason: newestPrevious.EndReason, BoundaryAccuracy: accuracy,
		ScheduledStartMS: oldestPrevious.ScheduledStartMS, ScheduledEndMS: newestPrevious.ScheduledEndMS,
	}}
}

func (t *projectionTrack) historyGroupEnd(start int) (int, bool) {
	head := t.cycles[start]
	if !t.historyCycle(head) {
		return 0, false
	}
	for i := start + 1; i < len(t.cycles); i++ {
		older, newer := t.cycles[i], t.cycles[i-1]
		if !validProjectionCycle(older) {
			return 0, false // cannot distinguish an older period from a missing fragment
		}
		if *head.ScheduledEndMS-*older.ScheduledEndMS > t.jitterMS() {
			return i, true // the lookahead row can bound the chain, but cannot enter it
		}
		if i >= projectionCycleLimit || (t.selected.Provider == "codex" && !older.stalePollution) || !t.samePeriod(head, older) ||
			!t.historyClosure(older) || !isEarlyQuotaReset(older.AccountQuotaCycle) ||
			*older.ActualEndMS != newer.ActualStartMS {
			return 0, false
		}
	}
	return len(t.cycles), true
}

func (t *projectionTrack) historyCycle(c projectionCycle) bool {
	return validProjectionCycle(c) && c.ActualStartMS > 0 && c.ActualStartMS >= t.query.ValidFromMS &&
		c.ActualStartMS < *c.ScheduledEndMS && c.firstObservedMS >= max(t.query.ValidFromMS, c.ActualStartMS-t.jitterMS()) &&
		c.firstObservedMS > 0 && c.firstObservedMS <= t.selected.ObservedAtMS && c.firstObservedMS < *c.ScheduledEndMS &&
		(t.query.ValidUntilMS == 0 || *c.ScheduledEndMS <= t.query.ValidUntilMS)
}

func (t *projectionTrack) historyClosure(c projectionCycle) bool {
	return t.historyCycle(c) && c.State == "closed" && c.ActualEndMS != nil &&
		*c.ActualEndMS > max(c.ActualStartMS, c.firstObservedMS) && *c.ActualEndMS <= t.selected.ObservedAtMS &&
		c.closedObservedMS >= c.firstObservedMS && c.closedObservedMS >= *c.ActualEndMS-t.jitterMS() &&
		c.closedObservedMS <= t.selected.ObservedAtMS
}

func (t *projectionTrack) historyResetTo(older, newer projectionCycle) bool {
	return t.historyClosure(older) && isEarlyQuotaReset(older.AccountQuotaCycle) &&
		*older.ActualEndMS < *older.ScheduledEndMS && *older.ActualEndMS <= newer.ActualStartMS &&
		*newer.ScheduledEndMS-*older.ScheduledEndMS > t.jitterMS() && *older.DurationSeconds == *newer.DurationSeconds
}

// A mode change can close a cycle whose start is newer than a subsequently
// backdated fixed head. The forecast cycle chain cannot see that barrier.
func (r *repository) rejectPreviousPeriodsAcrossModeChange(ctx context.Context, tracks []projectionTrack, history []previousPeriodTrack) error {
	const width = 4
	args := make([]any, 0, len(tracks)*width)
	for i, h := range history {
		if h.through != 0 {
			args = append(args, i, tracks[i].query.ActivationID, h.period.StartMS, tracks[i].selected.ObservedAtMS)
		}
	}
	if len(args) == 0 {
		return nil
	}
	rows, err := r.db.QueryContext(ctx, `with requests(k,activation,from_ms,through_ms) as (values `+projectionValues(len(args)/width, width)+`)
		select q.k from requests q where exists (
			select 1 from account_quota_cycles barrier
			where barrier.activation_id = q.activation and barrier.end_reason = 'mode_changed'
				and barrier.actual_end_ms between q.from_ms and q.through_ms
		)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		if err := rows.Scan(&i); err != nil {
			return err
		}
		history[i] = previousPeriodTrack{}
	}
	return rows.Err()
}

// Each guard gets its own clock slice, so a compacted monotone run cannot
// erase a real neighbor of a late observation or a same-clock conflict.
func historySampleRanges(from, through int64, guards []projectionSample) [][2]int64 {
	ranges := make([][2]int64, 0, 1+2*len(guards))
	for _, guard := range guards { // newest first
		at := guard.ObservedAtMS
		if at < from || at > through {
			continue
		}
		if at < through {
			ranges = append(ranges, [2]int64{at + 1, through})
		}
		ranges = append(ranges, [2]int64{at, at})
		through = at - 1
	}
	if from <= through {
		ranges = append(ranges, [2]int64{from, through})
	}
	return ranges
}

func (r *repository) loadPreviousPeriodSamples(ctx context.Context, tracks []projectionTrack, history []previousPeriodTrack) error {
	args := make([]any, 0, len(tracks)*historySampleRequestWidth)
	// Request at most one fragment per track per wave, with that track's
	// remaining quota plus one sentinel. No subsequent wave reads it once
	// exhausted. The number of batched queries is bounded by cycle depth.
	for fragment := range projectionCycleLimit {
		args = args[:0]
		for i := range history {
			h, t := &history[i], &tracks[i]
			if fragment >= h.through || h.exhausted {
				continue
			}
			c := t.cycles[fragment]
			through := t.selected.ObservedAtMS
			compactFrom, compactUntil := c.ActualStartMS, through
			if c.ActualEndMS != nil {
				through = min(through, *c.ActualEndMS)
				// A newer fragment's first sample can precede the seam by
				// jitter. Preserve all readings that can share its clocks.
				compactUntil = through - t.jitterMS()
			}
			// Codex never combines same-deadline split cycles. A valid opening
			// witness plus the persisted closure suffices without replay.
			if t.selected.Provider == "codex" {
				through = c.firstObservedMS
			}
			ranges, err := json.Marshal(historySampleRanges(c.firstObservedMS, through, h.guards))
			if err != nil {
				return err
			}
			args = append(args, i, t.selected.ID, t.query.WindowID, t.query.ActivationID, c.ID,
				string(ranges), compactFrom, compactUntil, previousPeriodSampleLimit-len(h.samples)+1)
		}
		if len(args) == 0 {
			break
		}
		if err := r.loadPreviousPeriodSampleWave(ctx, tracks, history, args, previousPeriodSampleLimit); err != nil {
			return err
		}
	}
	return nil
}

func (r *repository) loadPreviousPeriodSampleWave(ctx context.Context, tracks []projectionTrack, history []previousPeriodTrack, args []any, sampleLimit int) error {
	// Compact only reliable shared Claude headers in monotone runs with
	// unchanged geometry. Unknown/partial, late, equal-clock and conflicting
	// readings remain available to the proof, as do both sides of each drop.
	rows, err := r.db.QueryContext(ctx, `with requests(k,snapshot,win,activation,cycle,ranges,compact_from,compact_until,row_cap) as (values `+projectionValues(len(args)/historySampleRequestWidth, historySampleRequestWidth)+`)
		select q.k, -1, s.id, s.cycle_id, s.observed_at_ms, s.source, s.window_mode, s.boundary_accuracy,
			s.cycle_start_ms, s.cycle_end_ms, s.duration_seconds, s.used_percent, s.remaining_percent,
			coalesce(o.lifecycle_applied, 0) = 0`+projectionFingerprintColumns+`,
			coalesce(seed.provider = 'codex' and o.lifecycle_applied = 0 and o.id = c.first_observation_id
				and s.source = 'response_header' and o.source = s.source, 0)
		from requests q join account_quota_snapshots seed on seed.id = q.snapshot
		join account_quota_observations seed_obs on seed_obs.id = seed.observation_id
		join account_quota_cycles c on c.id = q.cycle
		join account_quota_snapshots s on s.id in (
			select id from (
				select id, row_number() over (order by observed_at_ms, id) as n from (
					select id, observed_at_ms, progress, compactable, boundary_accuracy, cycle_start_ms, cycle_end_ms, duration_seconds,
						lag(progress) over seq as before_used, lead(progress) over seq as after_used,
						lag(observed_at_ms) over seq as before_ms, lead(observed_at_ms) over seq as after_ms,
						lag(compactable) over seq as before_ok, lead(compactable) over seq as after_ok,
						lag(boundary_accuracy) over seq as before_accuracy, lead(boundary_accuracy) over seq as after_accuracy,
						lag(cycle_start_ms) over seq as before_start, lead(cycle_start_ms) over seq as after_start,
						lag(cycle_end_ms) over seq as before_end, lead(cycle_end_ms) over seq as after_end,
						lag(duration_seconds) over seq as before_duration, lead(duration_seconds) over seq as after_duration
					from (
						select h.id, h.observed_at_ms, h.boundary_accuracy, h.cycle_start_ms, h.cycle_end_ms, h.duration_seconds,
							cut.key as slice, coalesce(h.used_percent, 100-h.remaining_percent) as progress,
							(h.provider = 'claude' and h.model_scope_kind = 'all' and h.provider_window_id in ('five-hour','seven-day')
								and h.source = 'response_header' and ho.lifecycle_applied = 1 and h.window_mode = seed.window_mode
								and h.boundary_accuracy in ('exact','derived') and h.cycle_start_ms > 0
								and h.duration_seconds > 0 and h.cycle_end_ms > h.cycle_start_ms
								and h.observed_at_ms < h.cycle_end_ms and h.cycle_start_ms <= h.observed_at_ms + ?
								and h.observed_at_ms > q.compact_from and h.observed_at_ms < q.compact_until) as compactable
						from json_each(q.ranges) cut cross join account_quota_snapshots h
						left join account_quota_observations ho on ho.id = h.observation_id
							and ho.account_key = seed.account_key and ho.provider = seed.provider
							and ho.inventory_scope_key = seed_obs.inventory_scope_key
						where h.cycle_id = q.cycle and h.logical_window_id = q.win and h.activation_id = q.activation
							and h.account_key = seed.account_key and h.provider = seed.provider
							and h.provider_window_id = seed.provider_window_id and h.model_scope_kind = seed.model_scope_kind
							and h.model_scope_key is seed.model_scope_key and h.scope_fingerprint = seed.scope_fingerprint
							and h.observed_at_ms between json_extract(cut.value, '$[0]') and json_extract(cut.value, '$[1]')
					)
					window seq as (partition by slice order by observed_at_ms, id)
				) where (compactable and before_ok and after_ok
					and observed_at_ms > before_ms and observed_at_ms < after_ms
					and 0 <= before_used and before_used <= progress and progress <= after_used and after_used <= 100
					and before_accuracy = boundary_accuracy and after_accuracy = boundary_accuracy
					and before_start = cycle_start_ms and after_start = cycle_start_ms
					and before_end = cycle_end_ms and after_end = cycle_end_ms
					and before_duration = duration_seconds and after_duration = duration_seconds) is not true
			) where n <= q.row_cap
		)
		left join account_quota_observations o on o.id = s.observation_id
			and o.account_key = seed.account_key and o.provider = seed.provider
			and o.inventory_scope_key = seed_obs.inventory_scope_key
		order by q.k, s.observed_at_ms, s.id`, append(args, projectionRoundingJitterMS)...)
	if err != nil {
		return err
	}
	touched := make([]int, 0, len(history))
	touchedSeen := make([]bool, len(history))
	for rows.Next() {
		i, _, sample, err := scanProjectionSample(rows, tracks, true)
		if err != nil {
			_ = rows.Close()
			return err
		}
		h := &history[i]
		if len(h.samples) == sampleLimit {
			h.exhausted = true
		} else {
			h.samples = append(h.samples, sample)
			if !touchedSeen[i] {
				touchedSeen[i] = true
				touched = append(touched, i)
			}
		}
	}
	rowsErr := rows.Err()
	closeErr := rows.Close()
	if rowsErr != nil {
		return rowsErr
	}
	if closeErr != nil {
		return closeErr
	}
	for _, i := range touched {
		if err := r.resolveProjectionSamplesCanonicalization(ctx, history[i].samples); err != nil {
			return err
		}
	}
	return nil
}

func (r *repository) loadPreviousPeriodGuards(ctx context.Context, tracks []projectionTrack, history []previousPeriodTrack) error {
	var args []any
	for i, h := range history {
		t := &tracks[i]
		if h.through != 0 && !h.exhausted && t.selected.Provider != "codex" {
			args = append(args, i, t.selected.ID, h.period.StartMS, t.selected.ObservedAtMS)
		}
	}
	if len(args) == 0 {
		return nil
	}
	rows, err := r.queryLateProjectionSamples(ctx, args, previousPeriodLateLimit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		i, _, sample, err := scanProjectionSample(rows, tracks, false)
		if err != nil {
			return err
		}
		h := &history[i]
		if len(h.guards) == previousPeriodLateLimit {
			h.exhausted = true
		} else {
			h.guards = append(h.guards, sample)
		}
	}
	return rows.Err()
}

func (t *projectionTrack) proveHistoryPeriod(cycles []projectionCycle, h *previousPeriodTrack, start, end int64) (int, bool) {
	byID := make(map[int64]projectionCycle, len(cycles))
	for _, c := range cycles {
		byID[c.ID] = c
	}
	head, oldest := cycles[0], cycles[len(cycles)-1]
	corroboratedZero := t.corroboratedAntigravityZeroCycles(head, byID, h.samples, true)
	fits := func(s projectionSample) bool {
		return t.fitsProjectionSample(s, head, byID, corroboratedZero, true)
	}
	var samples []projectionSample
	opening := make(map[int64]bool, len(cycles))
	for _, s := range h.samples {
		if c, ok := byID[s.CycleID]; ok {
			if s.ObservedAtMS == c.firstObservedMS && fits(s) && (!s.late || s.linkedHistoryOpening) {
				opening[c.ID] = true
			}
			samples = append(samples, s)
		}
	}
	if len(opening) != len(cycles) {
		return 0, false
	}
	for _, s := range h.guards {
		if s.ObservedAtMS >= start && s.ObservedAtMS < end && t.lateBelongsTo(s, head) {
			samples = append(samples, s)
		}
	}
	sort.Slice(samples, func(i, j int) bool {
		if samples[i].ObservedAtMS != samples[j].ObservedAtMS {
			return samples[i].ObservedAtMS < samples[j].ObservedAtMS
		}
		return samples[i].ID < samples[j].ID
	})
	refills := 0
	var last forecastPoint
	seen := map[int64]bool{oldest.ID: true}
	for i := 0; i < len(samples); {
		j := i + 1
		for j < len(samples) && samples[j].ObservedAtMS == samples[i].ObservedAtMS {
			j++
		}
		p, conflict := t.counterPoint(samples[i:j], fits, byID, corroboratedZero, 0)
		i = j
		if conflict {
			return 0, false
		}
		if !p.exists {
			continue
		}
		if !p.usable || p.at < start-t.jitterMS() || p.at >= end {
			return 0, false
		}
		newFragment := p.cycle != 0 && !seen[p.cycle]
		drop := last.exists && last.used-p.used >= projectionDeltaPP-projectionPercentEpsilon
		if drop || newFragment {
			codexPollutionTransition := t.selected.Provider == "codex" &&
				newFragment && !drop &&
				last.exists && byID[last.cycle].stalePollution &&
				last.real && last.confirmed && p.real && p.confirmed &&
				p.used <= quotaResetNearZeroPercent
			if codexPollutionTransition {
				// Collapsed Codex stale-pollution fragments belong to one logical cycle, not a refill.
			} else {
				if t.selected.Provider == "codex" || !drop || !last.real || !last.confirmed || !p.real || !p.confirmed {
					return 0, false
				}
				refills++
			}
		}
		if p.real {
			seen[p.cycle] = true
			last = p
		} else if !last.exists || p.used-last.used >= projectionDeltaPP-projectionPercentEpsilon {
			// A late guard cannot replace a real witness on either side of a drop.
			last = p
		}
	}
	return refills, len(seen) == len(cycles)
}
