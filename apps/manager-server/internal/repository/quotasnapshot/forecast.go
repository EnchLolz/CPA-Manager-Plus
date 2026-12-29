package quotasnapshot

import (
	"context"
	"math"
	"sort"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

const (
	projectionRoundingJitterMS = int64(1000) // integer response-header seconds versus API milliseconds
	projectionDeltaPP          = 1.0
	projectionPercentEpsilon   = 1e-7
)

func projectionProvider(s model.AccountQuotaSnapshot) bool {
	switch s.Provider {
	case "codex", "claude":
		return true
	case "antigravity":
		id := strings.ToLower(s.ProviderWindowID)
		return strings.HasPrefix(id, "gemini-") || strings.HasPrefix(id, "claude-")
	default:
		return false
	}
}

func (t *projectionTrack) jitterMS() int64 {
	if t.selected.Provider == "codex" {
		return quotaBoundaryJitterMS
	}
	return projectionRoundingJitterMS
}

func validProjectionCycle(c projectionCycle) bool {
	return c.ScheduledStartMS != nil && c.ScheduledEndMS != nil && c.DurationSeconds != nil &&
		*c.ScheduledStartMS > 0 && *c.ScheduledEndMS > *c.ScheduledStartMS && *c.DurationSeconds > 0 &&
		(c.BoundaryAccuracy == "exact" || c.BoundaryAccuracy == "derived")
}

func (t *projectionTrack) samePeriod(a, b projectionCycle) bool {
	return validProjectionCycle(a) && validProjectionCycle(b) && *a.DurationSeconds == *b.DurationSeconds &&
		absInt64(*a.ScheduledEndMS-*b.ScheduledEndMS) <= t.jitterMS() &&
		absInt64(*a.ScheduledStartMS-*b.ScheduledStartMS) <= t.jitterMS()
}

func (t *projectionTrack) partitionCycles() {
	if len(t.cycles) == 0 || !projectionProvider(t.selected) || t.query.CurrentCycleID == 0 {
		return
	}
	head := t.cycles[0]
	if head.ID != t.selected.CycleID || !validProjectionCycle(head) ||
		absInt64(*head.ScheduledEndMS-t.query.CurrentEndMS) > t.jitterMS() ||
		(head.ActualEndMS != nil && t.selected.ObservedAtMS >= *head.ActualEndMS) ||
		(head.firstObservedMS > t.selected.ObservedAtMS) ||
		t.selected.ObservedAtMS < head.ActualStartMS-t.jitterMS() {
		return
	}
	if t.selected.ObservedAtMS >= *head.ScheduledEndMS && !t.inLegacyActiveTail(head, t.selected.ObservedAtMS) {
		return
	}
	// A Codex rollover is a new accounting cycle, never an in-period refill.
	// Only already-persisted same-period stale-pollution fragments chain back
	// to recover the cycle's real start without replaying per-request headers.
	if t.selected.Provider == "codex" {
		if head.stalePollutionTruncated {
			return
		}
		count := 1
		queryMatched := head.ID == t.query.CurrentCycleID
		for count < len(t.cycles) &&
			t.samePeriod(head, t.cycles[count]) &&
			t.cycles[count].stalePollution &&
			t.cycles[count].ActualEndMS != nil &&
			*t.cycles[count].ActualEndMS == t.cycles[count-1].ActualStartMS {
			if count >= projectionCycleLimit {
				// Chain exceeds the projection lookahead window: fail closed
				// rather than emitting a truncated cycle as complete.
				return
			}
			if t.cycles[count].ID == t.query.CurrentCycleID {
				queryMatched = true
			}
			count++
		}
		if !queryMatched {
			return
		}
		t.currentCount = count
		return
	}
	if head.ID != t.query.CurrentCycleID {
		return
	}
	t.currentCount = 1
	for t.currentCount < len(t.cycles) && t.samePeriod(head, t.cycles[t.currentCount]) {
		if t.currentCount == projectionCycleLimit {
			t.incomplete = true
			return
		}
		if !t.contiguousFragment(t.cycles[t.currentCount], t.cycles[t.currentCount-1]) {
			t.incomplete = true
		}
		t.currentCount++
	}
	if previous := t.previousHead(); previous != nil && validProjectionCycle(*previous) &&
		previous.EndReason == "scheduled" && previous.ActualEndMS != nil &&
		*previous.DurationSeconds == *head.DurationSeconds &&
		absInt64(*previous.ActualEndMS-*previous.ScheduledEndMS) <= t.jitterMS() &&
		absInt64(*previous.ScheduledEndMS-t.cycles[t.currentCount-1].ActualStartMS) <= t.jitterMS() {
		t.previousCount = 1
		for i := t.currentCount + 1; i < len(t.cycles) && t.samePeriod(*previous, t.cycles[i]); i++ {
			if i == projectionCycleLimit {
				t.previousIncomplete = true
				break
			}
			if !t.contiguousFragment(t.cycles[i], t.cycles[i-1]) {
				t.previousIncomplete = true
			}
			t.previousCount++
		}
	}
}

func (t *projectionTrack) contiguousFragment(older, newer projectionCycle) bool {
	return (older.EndReason == "early_reset" || older.EndReason == "provider_reset") && older.ActualEndMS != nil &&
		absInt64(*older.ActualEndMS-newer.ActualStartMS) <= t.jitterMS()
}

func (t *projectionTrack) previousHead() *projectionCycle {
	if t.currentCount < len(t.cycles) {
		return &t.cycles[t.currentCount]
	}
	return nil
}

func confirmedProjectionBoundary(s model.AccountQuotaSnapshot, anchoredZero bool) bool {
	return isReliableLifecycleBoundary(s) && (anchoredZero || !isProvisionalZeroBoundary(s)) &&
		*s.CycleStartMS > 0 && *s.CycleEndMS > *s.CycleStartMS && *s.DurationSeconds > 0 &&
		s.ObservedAtMS < *s.CycleEndMS
}

func projectionUsed(s model.AccountQuotaSnapshot) (float64, bool) {
	var used float64
	if s.UsedPercent != nil {
		used = *s.UsedPercent
	} else if s.RemainingPercent != nil {
		used = 100 - *s.RemainingPercent
	} else {
		return 0, false
	}
	return used, !math.IsNaN(used) && used >= 0 && used <= 100
}

func (t *projectionTrack) project(ctx context.Context) (QuotaProjection, error) {
	used, hasCounter := projectionUsed(t.selected)
	if !projectionProvider(t.selected) {
		return QuotaProjection{}, nil
	}
	var out QuotaProjection
	if hasCounter {
		out.Forecast = &model.AccountQuotaForecastSegment{
			StartMS: t.selected.ObservedAtMS, BaselineObservedAtMS: t.selected.ObservedAtMS, BaselineUsedPercent: used,
			ObservedAtMS: t.selected.ObservedAtMS, UsedPercent: used, TransitionKind: "provisional", Reason: "unconfirmed_boundary",
		}
	}
	if t.currentCount == 0 {
		return out, nil
	}
	early := false
	if p := t.previousHead(); p != nil && validProjectionCycle(*p) && t.contiguousFragment(*p, t.cycles[t.currentCount-1]) &&
		*p.ScheduledEndMS > t.cycles[t.currentCount-1].ActualStartMS &&
		*t.cycles[0].ScheduledEndMS > *p.ScheduledEndMS+t.jitterMS() && *t.cycles[0].DurationSeconds == *p.DurationSeconds {
		early = true
	}
	if t.selected.Provider == "codex" {
		c := t.cycles[0]
		oldest := t.cycles[t.currentCount-1]
		start := oldest.ActualStartMS
		if !hasCounter || !confirmedProjectionBoundary(t.selected, hasAnchoredZeroCycleKey(c.ProviderCycleKey)) ||
			start <= 0 || start < t.query.ValidFromMS || (t.query.ValidUntilMS > 0 && t.query.CurrentEndMS > t.query.ValidUntilMS) ||
			absInt64(*t.selected.CycleEndMS-t.query.CurrentEndMS) > t.jitterMS() || *t.selected.DurationSeconds != *c.DurationSeconds ||
			absInt64(start-*c.ScheduledStartMS) > t.jitterMS() || absInt64(start-*t.selected.CycleStartMS) > t.jitterMS() {
			return out, nil
		}
		out.Accounting = &model.AccountQuotaAccountingCycle{StartMS: start, EndMS: t.query.CurrentEndMS, Complete: true}
		kind := "scheduled"
		if early {
			kind = "early_reset"
		} else if p := t.previousHead(); p != nil && t.currentCount < projectionCycleLimit &&
			validProjectionCycle(*p) && p.EndReason == "scheduled" && p.ActualEndMS != nil &&
			*p.DurationSeconds == *c.DurationSeconds && absInt64(*p.ActualEndMS-*p.ScheduledEndMS) <= t.jitterMS() &&
			*p.ActualEndMS <= start+t.jitterMS() {
			pStart := p.ActualStartMS
			truncated := p.stalePollutionTruncated
			for j := t.currentCount + 1; j < len(t.cycles) &&
				t.cycles[j].stalePollution && t.samePeriod(*p, t.cycles[j]) &&
				t.cycles[j].ActualEndMS != nil && *t.cycles[j].ActualEndMS == t.cycles[j-1].ActualStartMS; j++ {
				if j >= projectionCycleLimit {
					truncated = true
					break
				}
				pStart = t.cycles[j].ActualStartMS
			}
			if !truncated && pStart >= t.query.ValidFromMS && absInt64(pStart-*p.ScheduledStartMS) <= t.jitterMS() {
				out.Accounting.PreviousStartMS, out.Accounting.PreviousEndMS = &pStart, p.ActualEndMS
			}
		}
		out.Forecast = &model.AccountQuotaForecastSegment{StartMS: start, BaselineObservedAtMS: start,
			ObservedAtMS: t.selected.ObservedAtMS, UsedPercent: used, TransitionKind: kind, Eligible: t.selected.ObservedAtMS >= start}
		return out, nil
	}
	provisional := out
	currentCycles, currentSamples := t.cycles[:t.currentCount], t.samples
	currentEnd := t.query.CurrentEndMS
	var corrected *projectionCycle
	if t.currentCount == 1 && !t.incomplete && !early && !t.legacyOpeningBlocked {
		if c, samples, ok := t.legacyAntigravityPeriod(ctx, currentCycles[0], currentSamples, currentSamples, t.previousHead(), nil); ok {
			currentCycles, currentSamples = []projectionCycle{c}, samples
			currentEnd = *c.ScheduledEndMS
			corrected = &c
		}
		if err := ctx.Err(); err != nil {
			return QuotaProjection{}, err
		}
	}
	if corrected != nil && t.selected.ObservedAtMS >= currentEnd || corrected == nil && t.inLegacyActiveTail(currentCycles[0], t.selected.ObservedAtMS) {
		return out, nil
	}
	if corrected == nil && len(currentSamples) > 0 && t.selected.Provider == "antigravity" {
		// The extra late guards are only relevant to a proven extension.
		filtered := currentSamples[:0]
		for _, s := range currentSamples {
			if !t.legacyActiveTailGuard(s) {
				filtered = append(filtered, s)
			}
		}
		currentSamples = filtered
	}
	current := t.readPeriod(currentCycles, currentSamples, t.incomplete, early, t.selected.ID, corrected != nil)
	if current.accounting == nil {
		return out, nil
	}
	out.Accounting = current.accounting
	if current.forecast != nil {
		out.Forecast = current.forecast
	}
	// Normally use the selected field's deadline; verified legacy evidence
	// can establish that the stored deadline belonged to the idle poll.
	out.Accounting.EndMS = currentEnd
	if corrected != nil && out.Accounting.Complete && !current.discontinuous {
		out.CorrectedActiveCycle = &corrected.AccountQuotaCycle
	} else if corrected != nil {
		// Do not publish a different interval when conflicting or truncated
		// evidence prevents publishing the corresponding active boundary.
		return provisional, nil
	}
	if t.previousCount > 0 && out.Accounting.Complete && !early {
		previous := t.readPeriod(t.cycles[t.currentCount:t.currentCount+t.previousCount], t.previousSamples, t.previousIncomplete, false, 0, false)
		if p := previous.accounting; p != nil && p.Complete && p.RefillCount == 0 && !previous.discontinuous &&
			absInt64(p.EndMS-out.Accounting.StartMS) <= t.jitterMS() && p.StartMS < out.Accounting.StartMS {
			out.Accounting.PreviousStartMS = &p.StartMS
			out.Accounting.PreviousEndMS = &p.EndMS
		}
	}
	return out, nil
}

type projectionPeriod struct {
	accounting    *model.AccountQuotaAccountingCycle
	forecast      *model.AccountQuotaForecastSegment
	discontinuous bool
}

func (t *projectionTrack) readPeriod(cycles []projectionCycle, samples []projectionSample, incomplete, early bool, selectedID int64, corrected bool) projectionPeriod {
	head, oldest := cycles[0], cycles[len(cycles)-1]
	end := *head.ScheduledEndMS
	byID := make(map[int64]projectionCycle, len(cycles))
	for _, c := range cycles {
		byID[c.ID] = c
		if c.firstObservedMS == 0 || c.firstObservedMS < t.query.ValidFromMS {
			incomplete = true
		}
	}
	corroboratedZero := t.corroboratedAntigravityZeroCycles(head, byID, samples, false)
	fits := func(s projectionSample) bool {
		return t.fitsProjectionSample(s, head, byID, corroboratedZero, false)
	}
	// A cycle row alone (in particular a legacy sliding Codex zero) is not
	// an anchor. Find the earliest retained, confirmed geometry for this period.
	var earliestStart int64
	seenOldest := false
	for _, s := range samples {
		if !s.late && fits(s) {
			if !isAntigravityIdleRefillOpening(s, byID[s.CycleID]) && (earliestStart == 0 || *s.CycleStartMS < earliestStart) {
				earliestStart = *s.CycleStartMS
			}
			if s.CycleID == oldest.ID && s.ObservedAtMS == oldest.firstObservedMS {
				seenOldest = true
			}
		}
	}
	if earliestStart == 0 {
		return projectionPeriod{}
	}
	start := earliestStart
	if early || corrected {
		start = oldest.ActualStartMS
	}
	if start <= 0 || start >= end || (t.query.ValidFromMS != 0 && start < t.query.ValidFromMS) ||
		(t.query.ValidUntilMS != 0 && end > t.query.ValidUntilMS) {
		return projectionPeriod{}
	}
	if !seenOldest || (!early && oldest.ActualStartMS-earliestStart > t.jitterMS()) {
		incomplete = true
	}
	// A prior period must be a full period, not the shortened tail of an
	// earlier reset or a period whose first fragment has gone missing.
	if selectedID == 0 && absInt64((end-start)/1000-*head.DurationSeconds) > t.jitterMS()/1000 {
		incomplete = true
	}
	p := projectionPeriod{accounting: &model.AccountQuotaAccountingCycle{StartMS: start, EndMS: end, Complete: !incomplete}}
	segment := model.AccountQuotaForecastSegment{StartMS: start, BaselineObservedAtMS: start, TransitionKind: "scheduled"}
	if early {
		segment.TransitionKind = "early_reset"
	}
	if incomplete {
		segment.TransitionKind = "counter_discontinuity"
	}
	var last forecastPoint
	// A changed expiry starts new accounting, but Claude and Antigravity
	// report the first counter at detection, not at an independent zero point.
	needBaseline := incomplete || early
	seenFragments := make(map[int64]bool, len(cycles))
	sort.Slice(samples, func(i, j int) bool {
		if samples[i].ObservedAtMS != samples[j].ObservedAtMS {
			return samples[i].ObservedAtMS < samples[j].ObservedAtMS
		}
		return samples[i].ID < samples[j].ID
	})
	for i := 0; i < len(samples); {
		j := i + 1
		for j < len(samples) && samples[j].ObservedAtMS == samples[i].ObservedAtMS {
			j++
		}
		point, conflict := t.counterPoint(samples[i:j], fits, byID, corroboratedZero, selectedID)
		i = j
		if conflict {
			p.accounting.Complete = false
			p.discontinuous, needBaseline = true, true
			last = forecastPoint{}
		}
		if !point.exists {
			continue
		}
		if conflict || !point.usable || point.at < start || point.at >= end {
			p.accounting.Complete = false
			p.discontinuous, needBaseline = true, true
			last = forecastPoint{}
			setForecastBaseline(&segment, point, "counter_discontinuity")
			publishForecast(&segment, &p, point, false, "conflicting_or_unconfirmed_counter")
			continue
		}
		newFragment := point.cycle != 0 && !seenFragments[point.cycle]
		if newFragment && point.real {
			seenFragments[point.cycle] = true
		}
		drop := last.used - point.used
		switch {
		case needBaseline:
			if !point.confirmed || !point.real {
				publishForecast(&segment, &p, point, false, "unconfirmed_baseline")
				continue
			}
			setForecastBaseline(&segment, point, segment.TransitionKind)
			needBaseline = false
		case last.exists && drop >= projectionDeltaPP-projectionPercentEpsilon:
			if t.selected.Provider != "codex" && last.real && last.confirmed && point.real && point.confirmed {
				setForecastBaseline(&segment, point, "quota_refill")
				p.accounting.RefillCount++
				// A later correction or rebaseline must not mutate this timestamp.
				at := point.at
				p.accounting.LastRefillAtMS = &at
			} else {
				p.accounting.Complete = false
				p.discontinuous = true
				setForecastBaseline(&segment, point, "counter_discontinuity")
				needBaseline = !point.real || !point.confirmed
			}
		case newFragment && point.cycle != oldest.ID && last.cycle != point.cycle && point.real:
			// Stored split without a confirmed chronological drop: do not
			// silently blend both sides or infer a refill from the split alone.
			p.accounting.Complete = false
			p.discontinuous = true
			setForecastBaseline(&segment, point, "counter_discontinuity")
			needBaseline = !point.confirmed
		case last.exists && drop > projectionPercentEpsilon && segment.TransitionKind == "scheduled":
			// A small correction does not move the synthetic P0 baseline.
			segment.TransitionKind = "counter_correction"
		}
		if point.real {
			last = point
		} else if !last.exists || math.Abs(last.used-point.used) >= projectionDeltaPP-projectionPercentEpsilon {
			// Material movement from a delayed sample cannot be used to
			// establish chronology for a subsequent refill.
			last = point
		}
		minimum := projectionPercentEpsilon
		if segment.TransitionKind == "quota_refill" || segment.TransitionKind == "counter_discontinuity" {
			minimum = projectionDeltaPP - projectionPercentEpsilon
		}
		eligible := !needBaseline && point.at > segment.BaselineObservedAtMS && (point.used == 100 || point.used-segment.BaselineUsedPercent >= minimum)
		// Counter ambiguity is recoverable; gaps in the actual cycle chain are not.
		if eligible && p.discontinuous && !incomplete && point.confirmed && point.real {
			p.accounting.Complete = true
		}
		publishForecast(&segment, &p, point, eligible, "insufficient_counter_delta")
	}
	return p
}

type forecastPoint struct {
	at, cycle                                 int64
	used                                      float64
	exists, real, usable, confirmed, selected bool
}

func (t *projectionTrack) fitsProjectionSample(s projectionSample, head projectionCycle, byID map[int64]projectionCycle, corroboratedZero map[int64]bool, requireWindowMode bool) bool {
	c, attached := byID[s.CycleID]
	if attached && corroboratedZero[c.ID] && isAntigravityIdleRefillOpening(s, c) {
		return true // the later verified reading establishes geometry, not the closing zero
	}
	anchoredZero := attached && (hasAnchoredZeroCycleKey(c.ProviderCycleKey) || corroboratedZero[c.ID])
	if s.canonicalized || (requireWindowMode && s.WindowMode != t.selected.WindowMode) {
		return false
	}
	return confirmedProjectionBoundary(s.AccountQuotaSnapshot, anchoredZero) &&
		*s.DurationSeconds == *head.DurationSeconds && absInt64(*s.CycleEndMS-*head.ScheduledEndMS) <= t.jitterMS() &&
		absInt64(*s.CycleStartMS-*head.ScheduledStartMS) <= t.jitterMS() &&
		*s.CycleStartMS-s.ObservedAtMS <= t.jitterMS()
}

func isAntigravityIdleRefillOpening(s projectionSample, c projectionCycle) bool {
	if s.Provider != "antigravity" || s.late || s.WindowMode != "fixed" || s.BoundaryAccuracy != "unknown" ||
		(s.Source != "api_query" && s.Source != "inspection") || !strings.Contains(c.ProviderCycleKey, antigravityIdleRefillCycleKeySuffix) ||
		s.ObservedAtMS != c.ActualStartMS || s.ObservedAtMS != c.firstObservedMS {
		return false
	}
	used, ok := projectionUsed(s.AccountQuotaSnapshot)
	return ok && used == 0
}

func (t *projectionTrack) corroboratedAntigravityZeroCycles(head projectionCycle, byID map[int64]projectionCycle, samples []projectionSample, requireWindowMode bool) map[int64]bool {
	if t.selected.Provider != "antigravity" {
		return nil
	}
	var corroborated map[int64]bool
	for _, s := range samples {
		if s.late || s.canonicalized {
			continue
		}
		if _, attached := byID[s.CycleID]; !attached {
			continue
		}
		if t.fitsProjectionSample(s, head, byID, nil, requireWindowMode) {
			if corroborated == nil {
				corroborated = make(map[int64]bool, len(byID))
			}
			corroborated[s.CycleID] = true
		}
	}
	return corroborated
}

func (t *projectionTrack) counterPoint(samples []projectionSample, fits func(projectionSample) bool, cycles map[int64]projectionCycle, corroboratedZero map[int64]bool, selectedID int64) (forecastPoint, bool) {
	var point forecastPoint
	var duration, minStart, maxStart, minEnd, maxEnd int64
	low, high := 101.0, -1.0
	conflict := false
	for _, s := range samples {
		c, attached := cycles[s.CycleID]
		confirmed := fits(s)
		anchoredZero := attached && (hasAnchoredZeroCycleKey(c.ProviderCycleKey) || corroboratedZero[c.ID])
		if confirmedProjectionBoundary(s.AccountQuotaSnapshot, anchoredZero) {
			start, end := *s.CycleStartMS, *s.CycleEndMS
			if duration == 0 {
				duration, minStart, maxStart, minEnd, maxEnd = *s.DurationSeconds, start, start, end, end
			} else {
				minStart, maxStart = min(minStart, start), max(maxStart, start)
				minEnd, maxEnd = min(minEnd, end), max(maxEnd, end)
				conflict = conflict || duration != *s.DurationSeconds || maxStart-minStart > t.jitterMS() || maxEnd-minEnd > t.jitterMS()
			}
			conflict = conflict || !confirmed
		}
		used, ok := projectionUsed(s.AccountQuotaSnapshot)
		if !ok {
			continue
		}
		low, high = min(low, used), max(high, used)
		// An attached Claude header may report progress without timing.
		// It can advance a known segment but cannot prove a refill or anchor.
		progressOnly := isClaudeSharedSnapshot(s.AccountQuotaSnapshot) && s.Source == "response_header" && attached &&
			s.CycleStartMS == nil && s.CycleEndMS == nil
		candidate := forecastPoint{at: s.ObservedAtMS, cycle: s.CycleID, used: used, exists: true, real: !s.late,
			usable: confirmed || progressOnly, confirmed: confirmed, selected: s.ID == selectedID}
		if !point.exists || candidate.selected || (!point.selected && betterForecastPoint(candidate, point)) {
			point = candidate
		}
	}
	return point, conflict || high-low >= projectionDeltaPP-projectionPercentEpsilon
}

func betterForecastPoint(a, b forecastPoint) bool {
	if a.real != b.real {
		return a.real
	}
	if a.confirmed != b.confirmed {
		return a.confirmed
	}
	return a.usable || !b.usable
}

func setForecastBaseline(s *model.AccountQuotaForecastSegment, p forecastPoint, kind string) {
	s.StartMS, s.BaselineObservedAtMS, s.BaselineUsedPercent = p.at, p.at, p.used
	s.TransitionKind = kind
}

func publishForecast(s *model.AccountQuotaForecastSegment, period *projectionPeriod, p forecastPoint, eligible bool, reason string) {
	if !p.selected {
		return
	}
	result := *s
	result.ObservedAtMS, result.UsedPercent, result.Eligible = p.at, p.used, eligible
	if !eligible {
		result.Reason = reason
	}
	period.forecast = &result
}
