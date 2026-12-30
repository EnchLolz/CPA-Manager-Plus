package quotasnapshot

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"sync"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

const (
	projectionBatchSize   = 64
	projectionCycleLimit  = 12
	projectionSampleLimit = 1024
	projectionLateLimit   = 128
)

// QuotaProjectionQuery identifies the actual quota field source (not necessarily
// the boundary field source), and fences it to the selected lifecycle generation.
// ValidFromMS and ValidUntilMS are inclusive lineage-era bounds; zero is unbounded.
type QuotaProjectionQuery struct {
	SnapshotID, WindowID, ActivationID int64
	CurrentCycleID, CurrentEndMS       int64
	ValidFromMS, ValidUntilMS          int64
}

type QuotaProjection struct {
	Accounting *model.AccountQuotaAccountingCycle
	Forecast   *model.AccountQuotaForecastSegment
	// CorrectedActiveCycle is set only for a verified legacy idle boundary.
	CorrectedActiveCycle *model.AccountQuotaCycle
}

type projectionCycle struct {
	model.AccountQuotaCycle
	firstObservedMS         int64
	closedObservedMS        int64 // lifecycle closure witness, scoped to the field source
	stalePollution          bool  // Codex same-period early_reset fragment split by stale predecessor spikes
	stalePollutionTruncated bool  // Codex same-period candidate chain exceeded projectionCycleLimit lookahead
}

type legacyRecoveryKey struct {
	snapshotID int64
	bound      int64
}

type legacyRecoveryResult struct {
	start int64
	end   int64
	acc   string
	ok    bool
}

type projectionTrack struct {
	query                          QuotaProjectionQuery
	selected                       model.AccountQuotaSnapshot
	cycles                         []projectionCycle // newest first, beginning at the field source's cycle
	currentCount, previousCount    int
	incomplete, previousIncomplete bool
	samples, previousSamples       []projectionSample
	legacyOpeningBlocked           bool
	legacyRecoveryMemo             map[legacyRecoveryKey]legacyRecoveryResult
}

type projectionSample struct {
	model.AccountQuotaSnapshot
	late                  bool // cannot establish a refill or a forecast baseline
	canonicalized         bool // stored geometry did not match the input fingerprint
	canonicalizationReady bool // canonicalization check has completed after rows.Close()
	linkedHistoryOpening  bool // late Codex header explicitly linked by the cycle's first observation
}

type canonicalRecoveryKey struct {
	id                int64
	contentHash       string
	provider          string
	providerWindowID  string
	windowMode        string
	boundaryAccuracy  string
	source            string
	inventoryScopeKey string
	hasStart          bool
	cycleStartMS      int64
	hasEnd            bool
	cycleEndMS        int64
	hasDuration       bool
	durationSeconds   int64
	hasUsed           bool
	usedBits          uint64
	hasRemaining      bool
	remainingBits     uint64
}

type canonicalRecoveryEntry struct {
	canonicalized bool
	recovered     bool
	origStart     int64
	origEnd       int64
	origAccuracy  string
}

type canonicalRecoveryCache struct {
	mu    sync.RWMutex
	limit int
	curr  map[canonicalRecoveryKey]canonicalRecoveryEntry
	prev  map[canonicalRecoveryKey]canonicalRecoveryEntry
}

func newCanonicalRecoveryCache(limit int) *canonicalRecoveryCache {
	if limit <= 0 {
		limit = 16384
	}
	half := max(limit/2, 1)
	return &canonicalRecoveryCache{
		limit: half,
		curr:  make(map[canonicalRecoveryKey]canonicalRecoveryEntry, min(half, 1024)),
		prev:  make(map[canonicalRecoveryKey]canonicalRecoveryEntry),
	}
}

func (c *canonicalRecoveryCache) get(key canonicalRecoveryKey) (canonicalRecoveryEntry, bool) {
	if c == nil {
		return canonicalRecoveryEntry{}, false
	}
	c.mu.RLock()
	if entry, ok := c.curr[key]; ok {
		c.mu.RUnlock()
		return entry, true
	}
	entry, ok := c.prev[key]
	c.mu.RUnlock()
	if !ok {
		return canonicalRecoveryEntry{}, false
	}
	c.put(key, entry)
	return entry, true
}

func (c *canonicalRecoveryCache) put(key canonicalRecoveryKey, entry canonicalRecoveryEntry) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if len(c.curr) >= c.limit {
		c.prev = c.curr
		c.curr = make(map[canonicalRecoveryKey]canonicalRecoveryEntry, min(c.limit, 1024))
	}
	c.curr[key] = entry
	c.mu.Unlock()
}

func makeCanonicalRecoveryKey(s model.AccountQuotaSnapshot) canonicalRecoveryKey {
	key := canonicalRecoveryKey{
		id:                s.ID,
		contentHash:       s.ContentHash,
		provider:          s.Provider,
		providerWindowID:  s.ProviderWindowID,
		windowMode:        s.WindowMode,
		boundaryAccuracy:  s.BoundaryAccuracy,
		source:            s.Source,
		inventoryScopeKey: s.InventoryScopeKey,
	}
	if s.CycleStartMS != nil {
		key.hasStart = true
		key.cycleStartMS = *s.CycleStartMS
	}
	if s.CycleEndMS != nil {
		key.hasEnd = true
		key.cycleEndMS = *s.CycleEndMS
	}
	if s.DurationSeconds != nil {
		key.hasDuration = true
		key.durationSeconds = *s.DurationSeconds
	}
	if s.UsedPercent != nil {
		key.hasUsed = true
		key.usedBits = math.Float64bits(*s.UsedPercent)
	}
	if s.RemainingPercent != nil {
		key.hasRemaining = true
		key.remainingBits = math.Float64bits(*s.RemainingPercent)
	}
	return key
}
const projectionFingerprintColumns = `, s.content_hash, s.window_kind, s.model_scope_kind,
	coalesce(s.model_scope_key, ''), coalesce(s.model_ids_json, ''), s.scope_fingerprint,
	coalesce(o.inventory_scope_key, ''), coalesce(s.source_observation_id, ''),
	s.used_value, s.limit_value, coalesce(s.quota_unit, ''), s.reset_credits_available,
	coalesce(s.reset_credits_json, ''), coalesce(s.plan_type, ''), coalesce(s.window_label, ''), coalesce(s.description, '')`

type QuotaProjectionOptions struct {
	SkipPreviousPeriodEvidence bool
}

// ProjectQuotaWindows reconstructs current accounting and forecast views from
// existing evidence. Each batch uses bounded indexed lookups; it does not read
// every row in an account and does not consult ancestor cycles for a local row.
func (r *repository) ProjectQuotaWindows(ctx context.Context, queries []QuotaProjectionQuery) (map[QuotaProjectionQuery]QuotaProjection, error) {
	return r.ProjectQuotaWindowsWithOptions(ctx, queries, QuotaProjectionOptions{})
}

func (r *repository) ProjectQuotaWindowsWithOptions(ctx context.Context, queries []QuotaProjectionQuery, opts QuotaProjectionOptions) (map[QuotaProjectionQuery]QuotaProjection, error) {
	result := make(map[QuotaProjectionQuery]QuotaProjection, len(queries))
	for from := 0; from < len(queries); from += projectionBatchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tracks, err := r.loadProjectionTracks(ctx, queries[from:min(from+projectionBatchSize, len(queries))])
		if err != nil {
			return nil, err
		}
		if err := r.loadCodexStalePollutionFlags(ctx, tracks); err != nil {
			return nil, err
		}
		for i := range tracks {
			tracks[i].partitionCycles()
		}
		if err := r.loadLateProjectionSamples(ctx, tracks); err != nil {
			return nil, err
		}
		if err := r.loadProjectionSamples(ctx, tracks); err != nil {
			return nil, err
		}
		if err := r.rejectLegacyActiveOpeningConflicts(ctx, tracks); err != nil {
			return nil, err
		}
		for i := range tracks {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if track := &tracks[i]; track.selected.ID != 0 {
				proj, projErr := track.project(ctx)
				if projErr != nil {
					return nil, projErr
				}
				result[track.query] = proj
			}
		}
		if !opts.SkipPreviousPeriodEvidence {
			if err := r.projectPreviousPeriods(ctx, tracks, result); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func projectionValues(count, width int) string {
	row := "(" + strings.TrimSuffix(strings.Repeat("?,", width), ",") + ")"
	return strings.TrimSuffix(strings.Repeat(row+",", count), ",")
}

func (r *repository) loadProjectionTracks(ctx context.Context, queries []QuotaProjectionQuery) ([]projectionTrack, error) {
	tracks := make([]projectionTrack, len(queries))
	args := make([]any, 0, 6*len(queries))
	for i, q := range queries {
		tracks[i].query = q
		args = append(args, i, q.SnapshotID, q.WindowID, q.ActivationID, q.ValidFromMS, q.ValidUntilMS)
	}
	rows, err := r.db.QueryContext(ctx, `with requests(k,snapshot,win,activation,from_ms,until_ms) as (values `+projectionValues(len(queries), 6)+`)
		select q.k, s.id, s.provider, s.provider_window_id, s.window_mode,
			s.source, s.observed_at_ms, s.boundary_accuracy, s.cycle_start_ms, s.cycle_end_ms,
			s.duration_seconds, s.used_percent, s.remaining_percent, coalesce(s.cycle_id, 0),
			coalesce(c.id, 0), c.provider_cycle_key, c.state, c.scheduled_start_ms, c.scheduled_end_ms,
			c.actual_start_ms, c.actual_end_ms, c.duration_seconds, c.boundary_accuracy, c.end_reason,
			first_obs.observed_at_ms, close_obs.observed_at_ms
		from requests q join account_quota_snapshots s on s.id = q.snapshot
		join account_quota_window_activations a on a.id = q.activation and a.window_id = q.win
		left join account_quota_cycles head on head.id = s.cycle_id and head.activation_id = a.id
		left join account_quota_cycles c on c.id in (
			select h.id from account_quota_cycles h
			where h.activation_id = a.id and h.actual_start_ms <= head.actual_start_ms
			order by h.actual_start_ms desc, h.id desc limit ?
		)
		left join account_quota_observations first_obs on first_obs.id = c.first_observation_id
		left join account_quota_observations close_obs on close_obs.id = c.last_observation_id
			and c.state = 'closed' and close_obs.lifecycle_applied = 1
			and close_obs.account_key = s.account_key and close_obs.provider = s.provider
			and close_obs.inventory_scope_key = (select inventory_scope_key from account_quota_observations where id = s.observation_id)
		where s.observation_id is not null and s.logical_window_id = a.window_id and s.activation_id = a.id
			and s.observed_at_ms >= q.from_ms and (q.until_ms = 0 or s.observed_at_ms <= q.until_ms)
		order by q.k, c.actual_start_ms desc, c.id desc`, append(args, projectionCycleLimit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var s model.AccountQuotaSnapshot
		var c projectionCycle
		var sStart, sEnd, sDuration, start, end, actualStart, actualEnd, duration, firstObserved sql.NullInt64
		var closedObserved sql.NullInt64
		var used, remaining sql.NullFloat64
		var key, state, accuracy, reason sql.NullString
		if err := rows.Scan(&i, &s.ID, &s.Provider, &s.ProviderWindowID, &s.WindowMode,
			&s.Source, &s.ObservedAtMS, &s.BoundaryAccuracy, &sStart, &sEnd, &sDuration, &used, &remaining, &s.CycleID,
			&c.ID, &key, &state, &start, &end, &actualStart, &actualEnd, &duration, &accuracy, &reason,
			&firstObserved, &closedObserved); err != nil {
			return nil, err
		}
		track := &tracks[i]
		if track.selected.ID == 0 {
			s.CycleStartMS, s.CycleEndMS, s.DurationSeconds = int64Pointer(sStart), int64Pointer(sEnd), int64Pointer(sDuration)
			s.UsedPercent, s.RemainingPercent = float64Pointer(used), float64Pointer(remaining)
			track.selected = s
		}
		if c.ID != 0 {
			c.ProviderCycleKey, c.State, c.BoundaryAccuracy, c.EndReason = key.String, state.String, accuracy.String, reason.String
			c.ActualStartMS, c.firstObservedMS = actualStart.Int64, firstObserved.Int64
			c.closedObservedMS = closedObserved.Int64
			c.ScheduledStartMS, c.ScheduledEndMS, c.ActualEndMS = int64Pointer(start), int64Pointer(end), int64Pointer(actualEnd)
			c.DurationSeconds = int64Pointer(duration)
			track.cycles = append(track.cycles, c)
		}
	}
	return tracks, rows.Err()
}

func (r *repository) loadCodexStalePollutionFlags(ctx context.Context, tracks []projectionTrack) error {
	candidateSet := make(map[int64]struct{})
	for i := range tracks {
		t := &tracks[i]
		if t.selected.Provider != "codex" || len(t.cycles) < 2 {
			continue
		}
		for j := 1; j < len(t.cycles); j++ {
			older, newer := t.cycles[j], t.cycles[j-1]
			if !t.samePeriod(older, newer) || older.EndReason != "early_reset" ||
				older.ActualEndMS == nil || *older.ActualEndMS != newer.ActualStartMS {
				continue
			}
			candidateSet[older.ID] = struct{}{}
			candidateSet[newer.ID] = struct{}{}
			if j+1 < len(t.cycles) {
				candidateSet[t.cycles[j+1].ID] = struct{}{}
			}
		}
	}
	if len(candidateSet) == 0 {
		return nil
	}
	args := make([]any, 0, len(candidateSet))
	placeholders := make([]string, 0, len(candidateSet))
	for id := range candidateSet {
		args = append(args, id)
		placeholders = append(placeholders, "?")
	}
	rows, err := r.db.QueryContext(ctx, `select s.cycle_id, `+quotaCycleEvidenceSnapshotColumns+`
		from account_quota_snapshots s
		left join account_quota_observations o on o.id = s.observation_id
		where s.cycle_id in (`+strings.Join(placeholders, ",")+`)
			and s.used_percent is not null
		order by s.cycle_id asc, s.observed_at_ms asc, s.id asc`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	evidenceByCycle := make(map[int64]*quotaCycleEvidence, len(candidateSet))
	for rows.Next() {
		var cycleID int64
		snapshot, err := scanQuotaCycleEvidenceSnapshot(rows, &cycleID)
		if err != nil {
			return err
		}
		if snapshot.UsedPercent == nil {
			continue
		}
		used := *snapshot.UsedPercent
		ev := evidenceByCycle[cycleID]
		if ev == nil {
			ev = &quotaCycleEvidence{}
			evidenceByCycle[cycleID] = ev
		}
		if ev.firstUsedPercent == nil {
			v := used
			ev.firstUsedPercent = &v
			ev.firstSource = snapshot.Source
		}
		v := used
		ev.lastUsedPercent = &v
		if used > quotaResetNearZeroPercent {
			if snapshot.Source != "response_header" {
				ev.hasNonHeaderHighUsed = true
			} else {
				ev.highSnapshots = append(ev.highSnapshots, snapshot)
			}
			if !ev.hasHighUsed {
				ev.hasHighUsed = true
				ev.minHighUsed = used
				ev.maxHighUsed = used
			} else {
				if used < ev.minHighUsed {
					ev.minHighUsed = used
				}
				if used > ev.maxHighUsed {
					ev.maxHighUsed = used
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range tracks {
		t := &tracks[i]
		if t.selected.Provider != "codex" || len(t.cycles) < 2 {
			continue
		}
		// Evaluate maximal contiguous same-period chains [start..end-1] and
		// require a closed predecessor witness at cycles[end] whose closing
		// counter matches every fragment's spike within the transition window.
		for start := 0; start < len(t.cycles)-1; {
			end := start + 1
			for end < len(t.cycles) {
				older, newer := t.cycles[end], t.cycles[end-1]
				if !t.samePeriod(t.cycles[start], older) || older.EndReason != "early_reset" ||
					older.ActualEndMS == nil || *older.ActualEndMS != newer.ActualStartMS ||
					older.ScheduledStartMS == nil ||
					*older.ActualEndMS-*older.ScheduledStartMS > quotaCodexStalePollutionWindowMS {
					break
				}
				oldEv, newEv := evidenceByCycle[older.ID], evidenceByCycle[newer.ID]
				if oldEv == nil || newEv == nil ||
					!oldEv.isStalePollutionFragment() ||
					newEv.firstSource != "response_header" ||
					newEv.firstUsedPercent == nil || *newEv.firstUsedPercent > quotaResetNearZeroPercent {
					break
				}
				end++
			}
			if end > start+1 && end == len(t.cycles) && len(t.cycles) > projectionCycleLimit {
				t.cycles[start].stalePollutionTruncated = true
			}
			if end > start+1 && end < len(t.cycles) {
				pred := t.cycles[end]
				head := t.cycles[start]
				predEv := evidenceByCycle[pred.ID]
				if predEv != nil && pred.State == "closed" && pred.EndReason != "mode_changed" &&
					pred.ScheduledEndMS != nil && head.ScheduledEndMS != nil &&
					pred.DurationSeconds != nil && head.DurationSeconds != nil &&
					*pred.DurationSeconds == *head.DurationSeconds &&
					*pred.ScheduledEndMS < *head.ScheduledEndMS-t.jitterMS() {
					allMatch := true
					for k := start + 1; k < end; k++ {
						if !evidenceByCycle[t.cycles[k].ID].matchesPredecessorPollution(ctx, pred.AccountQuotaCycle, *predEv, t.jitterMS()) {
							allMatch = false
							break
						}
					}
					if allMatch {
						for k := start + 1; k < end; k++ {
							t.cycles[k].stalePollution = true
						}
					}
				}
			}
			start = end
		}
	}
	return nil
}

func (r *repository) loadProjectionSamples(ctx context.Context, tracks []projectionTrack) error {
	type request struct {
		track, cycle  int
		from, through int64
	}
	requests := make([]request, 0, len(tracks)*2)
	for i := range tracks {
		t := &tracks[i]
		if t.selected.Provider == "codex" {
			continue
		}
		for j, c := range t.cycles[:t.currentCount+t.previousCount] {
			through := t.selected.ObservedAtMS
			if c.ActualEndMS != nil {
				through = min(through, *c.ActualEndMS)
			}
			floor := max(t.query.ValidFromMS, c.firstObservedMS)
			// Late guards are ordered newest first. Split around their timestamps
			// so compaction keeps both real neighbours and same-clock conflicts.
			guards := t.samples
			if j >= t.currentCount {
				guards = t.previousSamples
			}
			for _, guard := range guards {
				at := guard.ObservedAtMS
				if at < floor || at > through {
					continue
				}
				if at < through {
					requests = append(requests, request{i, j, at + 1, through})
				}
				requests = append(requests, request{i, j, at, at})
				through = at - 1
			}
			if through < floor {
				continue
			}
			requests = append(requests, request{i, j, floor, through})
		}
	}
	for from := 0; from < len(requests); from += projectionBatchSize {
		batch := requests[from:min(from+projectionBatchSize, len(requests))]
		args := make([]any, 0, len(batch)*6+1)
		for _, req := range batch {
			t := &tracks[req.track]
			args = append(args, req.track, req.cycle, t.cycles[req.cycle].ID, t.query.WindowID, req.from, req.through)
		}
		// Limit transitions, not requests. Keep the first and last readings,
		// equal-clock conflicts, both sides of a drop, and changes in geometry.
		// Only compress shared Claude headers: other scopes require validating
		// the original per-observation fingerprint before trusting geometry.
		rows, err := r.db.QueryContext(ctx, `with requests(k, fragment, cycle, win, from_ms, through_ms) as (values `+projectionValues(len(batch), 6)+`)
			select q.k, q.fragment, s.id, s.cycle_id, s.observed_at_ms, s.source, s.window_mode, s.boundary_accuracy,
				s.cycle_start_ms, s.cycle_end_ms, s.duration_seconds, s.used_percent, s.remaining_percent,
				coalesce(o.lifecycle_applied, 0) = 0`+projectionFingerprintColumns+`
			from requests q join account_quota_snapshots s on s.id in (
				select id from (
					select id, observed_at_ms, coalesce(used_percent, 100-remaining_percent) as progress,
						source, provider, provider_window_id, model_scope_kind,
						lag(coalesce(used_percent, 100-remaining_percent)) over seq as before_used,
						lead(coalesce(used_percent, 100-remaining_percent)) over seq as after_used,
						lag(observed_at_ms) over seq as before_ms, lead(observed_at_ms) over seq as after_ms,
						cycle_end_ms, lag(cycle_end_ms) over seq as before_end, lead(cycle_end_ms) over seq as after_end,
						boundary_accuracy, lag(boundary_accuracy) over seq as before_accuracy, lead(boundary_accuracy) over seq as after_accuracy,
						lag(source) over seq as before_source, lead(source) over seq as after_source
					from account_quota_snapshots h
					where h.cycle_id = q.cycle and h.logical_window_id = q.win
						and h.observed_at_ms between q.from_ms and q.through_ms
					window seq as (order by h.observed_at_ms, h.id)
				) where (provider = 'claude' and model_scope_kind = 'all' and provider_window_id in ('five-hour','seven-day')
					and source = 'response_header' and before_source = source and after_source = source
					and observed_at_ms > before_ms and observed_at_ms < after_ms
					and before_used <= progress and progress <= after_used
					and before_end is cycle_end_ms and after_end is cycle_end_ms
					and before_accuracy = boundary_accuracy and after_accuracy = boundary_accuracy) is not true
				order by observed_at_ms desc, id desc limit ?
			)
			left join account_quota_observations o on o.id = s.observation_id
			order by q.k, q.fragment, s.observed_at_ms desc, s.id desc`, append(args, projectionSampleLimit+1)...)
		if err != nil {
			return err
		}
		if err := r.collectProjectionSamples(ctx, rows, tracks); err != nil {
			return err
		}
	}
	return nil
}

// Read only the prefix missed by the ordinary active guard floor, and only
// when the attached evidence can otherwise correct a legacy cycle. This
// doesn't use the ordinary projection's evidence budget.
func (r *repository) rejectLegacyActiveOpeningConflicts(ctx context.Context, tracks []projectionTrack) error {
	var args []any
	for i := range tracks {
		t := &tracks[i]
		if t.selected.Provider != "antigravity" || t.currentCount != 1 || t.incomplete {
			continue
		}
		cycle := t.cycles[0]
		floor := max(t.query.ValidFromMS, *cycle.ScheduledStartMS)
		if floor >= cycle.firstObservedMS {
			continue
		}
		if _, _, ok := t.legacyAntigravityPeriod(ctx, cycle, t.samples, t.samples, t.previousHead(), nil); ok {
			args = append(args, i, t.selected.ID, floor, cycle.firstObservedMS-1)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if len(args) == 0 {
		return nil
	}
	rows, err := r.queryLateProjectionSamples(ctx, args, projectionLateLimit)
	if err != nil {
		return err
	}
	defer rows.Close()
	last, n := -1, 0
	for rows.Next() {
		i, _, s, err := scanProjectionSample(rows, tracks, false)
		if err != nil {
			return err
		}
		if i != last {
			last, n = i, 0
		}
		n++
		t := &tracks[i]
		used, ok := projectionUsed(s.AccountQuotaSnapshot)
		if n > projectionLateLimit || (ok && used > 0 && t.lateBelongsTo(s, t.cycles[0])) {
			t.legacyOpeningBlocked = true
		}
	}
	return rows.Err()
}

// Late unassigned rows are guard evidence only. Match the full stored window
// identity and the activation-era floor; never use a different credential's or
// generation's observations to establish a period, refill, or baseline.
func (r *repository) loadLateProjectionSamples(ctx context.Context, tracks []projectionTrack) error {
	args := make([]any, 0, len(tracks)*4+1)
	for i := range tracks {
		t := &tracks[i]
		if t.currentCount == 0 || t.selected.Provider == "codex" {
			continue
		}
		oldest := t.cycles[t.currentCount+t.previousCount-1]
		floor := max(t.query.ValidFromMS, oldest.firstObservedMS, *oldest.ScheduledStartMS-t.jitterMS())
		if floor <= 0 {
			continue
		}
		args = append(args, i, t.selected.ID, floor, t.selected.ObservedAtMS)
	}
	if len(args) == 0 {
		return nil
	}
	rows, err := r.queryLateProjectionSamples(ctx, args, projectionLateLimit)
	if err != nil {
		return err
	}
	return r.collectProjectionSamples(ctx, rows, tracks)
}

func (r *repository) queryLateProjectionSamples(ctx context.Context, args []any, limit int) (*sql.Rows, error) {
	cyclePred := `+h.cycle_id is null`
	if r.hasUnassignedWindowIndex(ctx) {
		cyclePred = `h.cycle_id is null`
	}
	return r.db.QueryContext(ctx, `with requests(k, snapshot, from_ms, through_ms) as (values `+projectionValues(len(args)/4, 4)+`)
		select q.k, -1, s.id, 0, s.observed_at_ms, s.source, s.window_mode, s.boundary_accuracy,
			s.cycle_start_ms, s.cycle_end_ms, s.duration_seconds, s.used_percent, s.remaining_percent, 1`+projectionFingerprintColumns+`
		from requests q join account_quota_snapshots seed on seed.id = q.snapshot
		join account_quota_window_activations a on a.id = seed.activation_id
		join account_quota_snapshots s on s.id in (
			select h.id from account_quota_snapshots h
			where h.account_key = seed.account_key and h.provider = seed.provider
				and h.provider_window_id = seed.provider_window_id and h.model_scope_kind = seed.model_scope_kind
				and h.model_scope_key is seed.model_scope_key and h.scope_fingerprint = seed.scope_fingerprint
				and h.observed_at_ms between max(q.from_ms,a.activated_at_ms) and q.through_ms
				and `+cyclePred+` and h.activation_id is null and h.observation_id is not null
				and h.boundary_accuracy in ('exact','derived')
				and exists (select 1 from account_quota_observations o
					where o.id = h.observation_id and o.inventory_scope_key = (
						select inventory_scope_key from account_quota_observations where id = seed.observation_id
					))
			order by h.observed_at_ms desc, h.id desc limit ?
		) join account_quota_observations o on o.id = s.observation_id
		order by q.k, s.observed_at_ms desc, s.id desc`, append(args, limit+1)...)
}

func (r *repository) collectProjectionSamples(ctx context.Context, rows *sql.Rows, tracks []projectionTrack) error {
	lastTrack, lastFragment, n := -1, -2, 0
	for rows.Next() {
		i, fragment, s, err := scanProjectionSample(rows, tracks, false)
		if err != nil {
			_ = rows.Close()
			return err
		}
		if i != lastTrack || fragment != lastFragment {
			lastTrack, lastFragment, n = i, fragment, 0
		}
		n++
		t := &tracks[i]
		if fragment < 0 {
			if n > projectionLateLimit {
				t.incomplete, t.previousIncomplete = true, true
			} else if t.lateBelongsTo(s, t.cycles[0]) || t.legacyActiveTailGuard(s) {
				t.samples = append(t.samples, s)
			} else if t.previousCount > 0 && t.lateBelongsTo(s, t.cycles[t.currentCount]) {
				t.previousSamples = append(t.previousSamples, s)
			}
		} else if fragment < t.currentCount {
			if n > projectionSampleLimit {
				t.incomplete = true
			} else {
				t.samples = append(t.samples, s)
			}
		} else if n > projectionSampleLimit {
			t.previousIncomplete = true
		} else {
			t.previousSamples = append(t.previousSamples, s)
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
	for i := range tracks {
		if err := r.resolveProjectionSamplesCanonicalization(ctx, tracks[i].samples); err != nil {
			return err
		}
		if err := r.resolveProjectionSamplesCanonicalization(ctx, tracks[i].previousSamples); err != nil {
			return err
		}
	}
	return nil
}

func scanProjectionSample(rows *sql.Rows, tracks []projectionTrack, includeHistoryOpening bool) (i, fragment int, s projectionSample, err error) {
	var start, end, duration, resetCredits sql.NullInt64
	var used, remaining, usedValue, limitValue sql.NullFloat64
	fields := [...]any{&i, &fragment, &s.ID, &s.CycleID, &s.ObservedAtMS, &s.Source, &s.WindowMode, &s.BoundaryAccuracy,
		&start, &end, &duration, &used, &remaining, &s.late,
		&s.ContentHash, &s.WindowKind, &s.ModelScopeKind, &s.ModelScopeKey, &s.ModelIDsJSON,
		&s.ScopeFingerprint, &s.InventoryScopeKey, &s.SourceObservationID, &usedValue, &limitValue,
		&s.QuotaUnit, &resetCredits, &s.ResetCreditsJSON, &s.PlanType, &s.WindowLabel, &s.Description, &s.linkedHistoryOpening}
	n := len(fields)
	if !includeHistoryOpening {
		n--
	}
	if err = rows.Scan(fields[:n]...); err != nil {
		return
	}
	s.Provider, s.ProviderWindowID = tracks[i].selected.Provider, tracks[i].selected.ProviderWindowID
	s.CycleStartMS, s.CycleEndMS, s.DurationSeconds = int64Pointer(start), int64Pointer(end), int64Pointer(duration)
	s.UsedPercent, s.RemainingPercent = float64Pointer(used), float64Pointer(remaining)
	if needsCanonicalizationCheck(s) {
		s.UsedValue, s.LimitValue = float64Pointer(usedValue), float64Pointer(limitValue)
		s.ResetCreditsAvailable = int64Pointer(resetCredits)
	} else {
		s.canonicalizationReady = true
	}
	return
}

func needsCanonicalizationCheck(s projectionSample) bool {
	return !s.late && (s.Provider == "antigravity" || (s.Provider == "claude" && !isClaudeSharedSnapshot(s.AccountQuotaSnapshot)))
}

func (r *repository) resolveProjectionSamplesCanonicalization(ctx context.Context, samples []projectionSample) error {
	if len(samples) == 0 {
		return nil
	}
	var cycleHints map[int64][]int64
	var cycleMisses map[int64]int
	var outsideShiftByCycle map[int64]int64
	var outsideShiftProbed map[int64]bool

	for idx := range samples {
		s := &samples[idx]
		if s.canonicalizationReady || !needsCanonicalizationCheck(*s) {
			s.canonicalizationReady = true
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Shared Claude snapshots already preserve original input timing.
		// Other refill providers could have canonicalized geometry in earlier
		// versions; require either an exact fingerprint match or a verified
		// small-jitter shift witness before trusting stored timing.
		if s.ContentHash == "" {
			s.canonicalized = true
			s.canonicalizationReady = true
			continue
		}
		cacheKey := makeCanonicalRecoveryKey(s.AccountQuotaSnapshot)
		if entry, ok := r.canonicalCache.get(cacheKey); ok {
			s.canonicalized = entry.canonicalized
			if entry.recovered {
				origStart, origEnd := entry.origStart, entry.origEnd
				s.CycleStartMS = &origStart
				s.CycleEndMS = &origEnd
				s.BoundaryAccuracy = entry.origAccuracy
			}
			s.canonicalizationReady = true
			continue
		}
		if model.QuotaSnapshotContentHash(s.AccountQuotaSnapshot) == s.ContentHash {
			s.canonicalized = false
			s.canonicalizationReady = true
			r.canonicalCache.put(cacheKey, canonicalRecoveryEntry{canonicalized: false})
			continue
		}
		if legacySnapshotContentHash(s.AccountQuotaSnapshot) == s.ContentHash {
			s.canonicalized = true
			s.canonicalizationReady = true
			r.canonicalCache.put(cacheKey, canonicalRecoveryEntry{canonicalized: true})
			continue
		}
		if outsideShift, hasOutside := outsideShiftByCycle[s.CycleID]; hasOutside && matchesExactShift(s.AccountQuotaSnapshot, outsideShift) {
			s.canonicalized = true
			s.canonicalizationReady = true
			r.canonicalCache.put(cacheKey, canonicalRecoveryEntry{canonicalized: true})
			continue
		}
		var hints []int64
		if cycleHints != nil {
			hints = cycleHints[s.CycleID]
		}
		recovered, delta, err := recoverCanonicalizedProjectionSample(ctx, s, hints)
		if err != nil {
			return err
		}
		if recovered {
			s.canonicalized = false
			s.canonicalizationReady = true
			r.canonicalCache.put(cacheKey, canonicalRecoveryEntry{
				canonicalized: false,
				recovered:     true,
				origStart:     *s.CycleStartMS,
				origEnd:       *s.CycleEndMS,
				origAccuracy:  s.BoundaryAccuracy,
			})
			if delta != 0 {
				if cycleHints == nil {
					cycleHints = make(map[int64][]int64)
				}
				cycleHints[s.CycleID] = appendUniqueDeltaHint(cycleHints[s.CycleID], delta)
			}
			continue
		}
		s.canonicalized = true
		s.canonicalizationReady = true
		r.canonicalCache.put(cacheKey, canonicalRecoveryEntry{canonicalized: true})
		if s.Provider == "antigravity" && isReliableLifecycleBoundary(s.AccountQuotaSnapshot) {
			if cycleMisses == nil {
				cycleMisses = make(map[int64]int)
			}
			cycleMisses[s.CycleID]++
			if cycleMisses[s.CycleID] >= 2 && !outsideShiftProbed[s.CycleID] {
				if outsideShiftProbed == nil {
					outsideShiftProbed = make(map[int64]bool)
				}
				outsideShiftProbed[s.CycleID] = true
				origStart, _, _, ok := model.RecoverCanonicalizedQuotaSnapshotBoundaryContext(
					ctx,
					s.AccountQuotaSnapshot,
					legacyAntigravityIdleShiftMS,
					false,
				)
				if err := ctx.Err(); err != nil {
					return err
				}
				if ok {
					if shift := origStart - *s.CycleStartMS; absInt64(shift) > projectionRoundingJitterMS {
						if outsideShiftByCycle == nil {
							outsideShiftByCycle = make(map[int64]int64)
						}
						outsideShiftByCycle[s.CycleID] = shift
					}
				}
			}
		}
	}
	return nil
}

func appendUniqueDeltaHint(hints []int64, delta int64) []int64 {
	for _, existing := range hints {
		if existing == delta {
			return hints
		}
	}
	if len(hints) >= 4 {
		copy(hints[1:], hints[:3])
		hints[0] = delta
		return hints
	}
	return append(hints, delta)
}

func matchesExactShift(snapshot model.AccountQuotaSnapshot, shiftMS int64) bool {
	if snapshot.ContentHash == "" || snapshot.CycleStartMS == nil || snapshot.CycleEndMS == nil {
		return false
	}
	origStart, origEnd := *snapshot.CycleStartMS+shiftMS, *snapshot.CycleEndMS+shiftMS
	if origStart <= 0 || origEnd <= origStart {
		return false
	}
	candidate := snapshot
	candidate.CycleStartMS = &origStart
	candidate.CycleEndMS = &origEnd
	if model.QuotaSnapshotContentHash(candidate) == snapshot.ContentHash {
		return true
	}
	if candidate.BoundaryAccuracy == "exact" {
		candidate.BoundaryAccuracy = "derived"
		return model.QuotaSnapshotContentHash(candidate) == snapshot.ContentHash
	}
	return false
}

func recoverCanonicalizedProjectionSample(ctx context.Context, s *projectionSample, hints []int64) (bool, int64, error) {
	if !isReliableLifecycleBoundary(s.AccountQuotaSnapshot) {
		return false, 0, nil
	}
	baseStart := *s.CycleStartMS
	allowSubsecond := s.Provider == "claude" || baseStart%1000 != 0 || *s.CycleEndMS%1000 != 0
	origStart, origEnd, origAccuracy, ok := model.RecoverCanonicalizedQuotaSnapshotBoundaryContext(
		ctx,
		s.AccountQuotaSnapshot,
		projectionRoundingJitterMS,
		allowSubsecond,
		hints...,
	)
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	if !ok {
		return false, 0, nil
	}
	s.CycleStartMS = &origStart
	s.CycleEndMS = &origEnd
	s.BoundaryAccuracy = origAccuracy
	return true, origStart - baseStart, nil
}

func (t *projectionTrack) lateBelongsTo(s projectionSample, c projectionCycle) bool {
	if !validProjectionCycle(c) || s.ObservedAtMS < *c.ScheduledStartMS || s.ObservedAtMS >= *c.ScheduledEndMS {
		return false
	}
	// A competing reliable geometry overlapping the same timestamp is also
	// relevant. It may invalidate a segment, but may never start a new one.
	return confirmedProjectionBoundary(s.AccountQuotaSnapshot, false) && *s.CycleStartMS <= s.ObservedAtMS+t.jitterMS() &&
		*s.DurationSeconds == *c.DurationSeconds
}
