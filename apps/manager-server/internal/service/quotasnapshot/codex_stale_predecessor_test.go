package quotasnapshot

import (
	"context"
	"fmt"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func writeCodexWeeklyHeader(t *testing.T, service *Service, atMS, startMS int64, used float64) {
	t.Helper()
	account := quotaSnapshotTestAccount()
	if err := service.WriteUsageEvents(context.Background(), []usage.Event{{
		TimestampMS: atMS, Provider: "codex", Model: "gpt-6.2-sol", AnalyticsModel: "gpt-6.2-sol",
		AuthFileSnapshot: account.AuthFileSnapshot, AuthProviderSnapshot: "codex", AuthIndex: account.AuthIndex,
		AccountSnapshot: account.AccountSnapshot, RequestID: fmt.Sprintf("codex-weekly-%d", atMS),
		ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
			PlanType: "pro", Primary: &usage.HeaderQuotaWindow{
				UsedPercent: &used, ResetAtMS: startMS + codexWeekSeconds*1000,
				WindowMinutes: new(float64(10080)),
			},
		}},
	}}); err != nil {
		t.Fatalf("write Codex weekly header at %d: %v", atMS, err)
	}
}

func TestCodexStalePredecessorHeadersDoNotSplitActiveCycleOrSuppressForecast(t *testing.T) {
	const dayMS = 24 * quotaLifecycleHourMS
	const dec27Start = quotaLifecycleBaseMS
	const dec28Start = dec27Start + dayMS
	const dec28End = dec28Start + codexWeekSeconds*1000
	const dec29Start = dec28Start + dayMS
	const dec29End = dec29Start + codexWeekSeconds*1000

	service := newQuotaSnapshotTestService(t, dec29Start+quotaLifecycleHourMS)

	// Previous cycle (12/27) climbs cleanly to 11%.
	writeCodexWeeklyHeader(t, service, dec27Start+1_000, dec27Start, 0)
	writeCodexWeeklyHeader(t, service, dec27Start+60_000, dec27Start, 5)
	writeCodexWeeklyHeader(t, service, dec28Start-12_000, dec27Start, 11)

	// New cycle (12/28) opens cleanly at 0%, then upstream alternates stale 12/27 (11%)
	// headers with fresh 12/28 (0%) headers for 15 minutes.
	writeCodexWeeklyHeader(t, service, dec28Start+322, dec28Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+15_319, dec27Start+14_000, 11) // stale 12/27!
	// Even immediately after a stale header arrives, query must stay on the active 12/28 cycle.
	duringTransition := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if duringTransition.UsedPercent == nil || *duringTransition.UsedPercent != 0 {
		t.Fatalf("stale predecessor header leaked into selected window: %+v", duringTransition)
	}
	if duringTransition.CurrentCycle == nil || duringTransition.CurrentCycle.ActualStartMS != dec28Start {
		t.Fatalf("unexpected current cycle during transition: %+v", duringTransition.CurrentCycle)
	}

	writeCodexWeeklyHeader(t, service, dec28Start+33_740, dec28Start+15_000, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+78_359, dec27Start+14_000, 11) // stale 12/27!
	writeCodexWeeklyHeader(t, service, dec28Start+164_835, dec28Start+15_000, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+322_907, dec27Start+14_000, 11) // stale 12/27!
	writeCodexWeeklyHeader(t, service, dec28Start+934_189, dec28Start+15_000, 0)

	// Real usage progresses from 0% to 17%.
	writeCodexWeeklyHeader(t, service, dec28Start+2*quotaLifecycleHourMS, dec28Start+15_000, 8)
	writeCodexWeeklyHeader(t, service, dec28Start+6*quotaLifecycleHourMS, dec28Start+15_000, 17)

	// Flood >8 consecutive detached stale predecessor headers STRICTLY AFTER the latest +6h
	// good observation (so lifecycle_applied=1 and they rank above it by observed_at_ms), then
	// query immediately BEFORE any newer good header arrives to prove SQL quarantine happens
	// before the 8-row per-source cap and never evicts the attached 17% active-cycle sample.
	for k := range 10 {
		writeCodexWeeklyHeader(t, service, dec28Start+6*quotaLifecycleHourMS+int64(k+1)*1000, dec27Start+14_000, 11)
	}

	// Verify only 2 cycles exist (12/27 and 12/28), with 13 unattached stale 11% snapshots.
	requireCodexCycleAndStaleCounts(t, service, 2, 13)

	w1228 := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w1228.CurrentCycle == nil || !w1228.CurrentCycle.ForecastEligible {
		t.Fatalf("12/28 cycle forecast suppressed: %+v", w1228.CurrentCycle)
	}
	if w1228.CurrentCycle.ActualStartMS != dec28Start {
		t.Fatalf("12/28 actual start = %d, want %d", w1228.CurrentCycle.ActualStartMS, dec28Start)
	}
	if w1228.AccountingCycle == nil || w1228.AccountingCycle.StartMS != dec28Start || w1228.AccountingCycle.EndMS != dec28End {
		t.Fatalf("12/28 accounting cycle = %+v, want [%d, %d)", w1228.AccountingCycle, dec28Start, dec28End)
	}
	if w1228.ForecastSegment == nil || !w1228.ForecastSegment.Eligible || w1228.ForecastSegment.UsedPercent != 17 {
		t.Fatalf("12/28 forecast segment = %+v, want eligible at 17%%", w1228.ForecastSegment)
	}
	if w1228.PreviousCycle == nil || w1228.PreviousCycle.ActualStartMS != dec27Start ||
		w1228.PreviousCycle.ActualEndMS == nil || *w1228.PreviousCycle.ActualEndMS != dec28Start {
		t.Fatalf("12/28 previous cycle = %+v, want 12/27 [%d, %d)", w1228.PreviousCycle, dec27Start, dec28Start)
	}

	// Genuine next-day reset (12/29) must open a distinct cycle and never merge with 12/28.
	writeCodexWeeklyHeader(t, service, dec29Start+500, dec29Start, 0)
	requireCodexCycleAndStaleCounts(t, service, 3, 13)
	w1229 := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w1229.CurrentCycle == nil || w1229.CurrentCycle.ActualStartMS != dec29Start ||
		w1229.CurrentCycle.ScheduledEndMS == nil || *w1229.CurrentCycle.ScheduledEndMS != dec29End {
		t.Fatalf("12/29 current cycle = %+v, want [%d, %d)", w1229.CurrentCycle, dec29Start, dec29End)
	}
	if w1229.AccountingCycle == nil || w1229.AccountingCycle.PreviousPeriod == nil {
		t.Fatalf("12/29 missing previous period: %+v", w1229.AccountingCycle)
	}
	if pp := w1229.AccountingCycle.PreviousPeriod; pp.StartMS != dec28Start || pp.EndMS != dec29Start {
		t.Fatalf("12/29 previous period = [%d, %d), want [%d, %d)", pp.StartMS, pp.EndMS, dec28Start, dec29Start)
	}
}

func requireCodexCycleAndStaleCounts(t *testing.T, service *Service, cycles, staleSnapshots int) {
	t.Helper()
	var actualCycles, actualStale int
	if err := service.store.SQLDB().QueryRow(`select (select count(*) from account_quota_cycles),
		(select count(*) from account_quota_snapshots where cycle_id is null and used_percent = 11)`).Scan(&actualCycles, &actualStale); err != nil || actualCycles != cycles || actualStale != staleSnapshots {
		t.Fatalf("cycle count=%d stale snapshot count=%d err=%v; want %d and %d", actualCycles, actualStale, err, cycles, staleSnapshots)
	}
}

func TestCodexReadSelfHealsLegacyPersistedStalePollutionFragments(t *testing.T) {
	const dayMS = 24 * quotaLifecycleHourMS
	const dec27Start = quotaLifecycleBaseMS
	const dec27End = dec27Start + codexWeekSeconds*1000
	const dec28Start = dec27Start + dayMS
	const dec28End = dec28Start + codexWeekSeconds*1000
	const dec28JitterStart = dec28Start + 15_000
	const dec28JitterEnd = dec28End + 15_000
	const frag1End = dec28Start + 33_740
	const frag2End = dec28Start + 164_835
	const frag3End = dec28Start + 287_933
	const frag4End = dec28Start + 934_189 // +15m34s after dec28Start
	const dec29ResetAt = dec28Start + dayMS - 80_000
	const dec29Start = dec28Start + dayMS
	const dec29End = dec29Start + codexWeekSeconds*1000

	service := newQuotaSnapshotTestService(t, dec29Start+quotaLifecycleHourMS)
	// Bootstrap window/activation via one initial 12/27 header.
	writeCodexWeeklyHeader(t, service, dec27Start+1_000, dec27Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start-10_000, dec27Start, 11)

	db := service.store.SQLDB()
	var windowID, activationID, cycle1227ID int64
	var accountKey, scopeFP, scopeKind, scopeKey, invScope string
	if err := db.QueryRow(`select w.id, a.id, c.id, w.account_key, w.scope_fingerprint,
			w.model_scope_kind, w.model_scope_key, w.inventory_scope_key
		from account_quota_windows w
		join account_quota_window_activations a on a.window_id = w.id
		join account_quota_cycles c on c.activation_id = a.id
		where w.provider_window_id = 'weekly' limit 1`).Scan(
		&windowID, &activationID, &cycle1227ID, &accountKey, &scopeFP,
		&scopeKind, &scopeKey, &invScope); err != nil {
		t.Fatalf("read bootstrap window: %v", err)
	}

	insertObsAndSnap := func(obsAtMS, cycleID, schedStart, schedEnd int64, used float64, tag string, restampedFromPrev bool) int64 {
		t.Helper()
		var obsID int64
		if err := db.QueryRow(`insert into account_quota_observations (
			observation_hash, account_key, provider, source, source_observation_id,
			inventory_scope_key, inventory_mode, observed_at_ms, window_count,
			lifecycle_applied, created_at_ms
		) values (?, ?, 'codex', 'response_header', ?, ?, 'delta', ?, 1, 1, ?) returning id`,
			"hash-"+tag, accountKey, "req-"+tag, invScope, obsAtMS, obsAtMS).Scan(&obsID); err != nil {
			t.Fatalf("insert obs %s: %v", tag, err)
		}
		var cycleIDArg any
		if cycleID > 0 {
			cycleIDArg = cycleID
		}
		origStart, origEnd := schedStart, schedEnd
		if restampedFromPrev {
			// Exercise realistic subsecond derived offset (+14,319 ms from predecessor deadline).
			origStart = dec27Start + 14_319
			origEnd = dec27End + 14_319
		}
		rem := 100 - used
		dur := int64(codexWeekSeconds)
		contentHash := model.QuotaSnapshotContentHash(model.AccountQuotaSnapshot{
			ProviderWindowID:    "weekly",
			WindowKind:          "weekly",
			WindowMode:          "fixed",
			ModelScopeKind:      scopeKind,
			ModelScopeKey:       scopeKey,
			ScopeFingerprint:    scopeFP,
			InventoryScopeKey:   invScope,
			Source:              "response_header",
			SourceObservationID: "req-" + tag,
			BoundaryAccuracy:    "derived",
			CycleStartMS:        &origStart,
			CycleEndMS:          &origEnd,
			DurationSeconds:     &dur,
			UsedPercent:         &used,
			RemainingPercent:    &rem,
		})
		if _, err := db.Exec(`insert into account_quota_snapshots (
			observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			scope_fingerprint, content_hash, source, source_observation_id, observed_at_ms,
			boundary_accuracy, cycle_start_ms, cycle_end_ms, duration_seconds,
			used_percent, remaining_percent, created_at_ms
		) values (?, ?, ?, ?, ?, 'codex', 'weekly', 'weekly', 'fixed', ?, ?,
			?, ?, 'response_header', ?, ?, 'derived', ?, ?, ?, ?, ?, ?)`,
			obsID, windowID, activationID, cycleIDArg, accountKey,
			scopeKind, scopeKey,
			scopeFP, contentHash, "req-"+tag, obsAtMS,
			schedStart, schedEnd, codexWeekSeconds, used, rem, obsAtMS); err != nil {
			t.Fatalf("insert snap %s: %v", tag, err)
		}
		return obsID
	}

	// Simulate the exact legacy rc.7 persisted DB state: 12/27 closed at dec28Start,
	// then 5 fragments for 12/28 (4 polluted [0%, 11%] fragments + 1 clean tail [0%..17%]).
	if _, err := db.Exec(`update account_quota_cycles
		set state = 'closed', actual_end_ms = ?, end_reason = 'early_reset', updated_at_ms = ?
		where id = ?`, dec28Start, dec28Start, cycle1227ID); err != nil {
		t.Fatalf("close 12/27 cycle: %v", err)
	}

	type fragSpec struct {
		key        string
		schedStart int64
		schedEnd   int64
		actStart   int64
		actEnd     *int64
		state      string
		endReason  string
		snaps      []struct {
			at   int64
			used float64
		}
	}
	f1End, f2End, f3End, f4End := frag1End, frag2End, frag3End, frag4End
	specs := []fragSpec{
		{key: "frag-216", schedStart: dec28Start, schedEnd: dec28End, actStart: dec28Start, actEnd: &f1End, state: "closed", endReason: "early_reset",
			snaps: []struct {
				at   int64
				used float64
			}{{dec28Start + 322, 0}, {dec28Start + 15_319, 11}}},
		{key: "frag-217", schedStart: dec28JitterStart, schedEnd: dec28JitterEnd, actStart: frag1End, actEnd: &f2End, state: "closed", endReason: "early_reset",
			snaps: []struct {
				at   int64
				used float64
			}{{frag1End, 0}, {frag1End + 44_000, 11}}},
		{key: "frag-219", schedStart: dec28JitterStart, schedEnd: dec28JitterEnd, actStart: frag2End, actEnd: &f3End, state: "closed", endReason: "early_reset",
			snaps: []struct {
				at   int64
				used float64
			}{{frag2End, 0}, {frag2End + 30_000, 11}}},
		{key: "frag-221", schedStart: dec28JitterStart - 1_000, schedEnd: dec28JitterEnd - 1_000, actStart: frag3End, actEnd: &f4End, state: "closed", endReason: "early_reset",
			snaps: []struct {
				at   int64
				used float64
			}{{frag3End, 0}, {frag3End + 35_000, 11}}},
		{key: "frag-223", schedStart: dec28JitterStart, schedEnd: dec28JitterEnd, actStart: frag4End, actEnd: nil, state: "active", endReason: "",
			snaps: []struct {
				at   int64
				used float64
			}{{frag4End, 0}, {dec28Start + 4*quotaLifecycleHourMS, 9}, {dec28Start + 12*quotaLifecycleHourMS, 17}}},
	}

	prevCycleID := cycle1227ID
	var tailCycleID int64
	var lastObsMS int64
	for i, sp := range specs {
		var cid int64
		if err := db.QueryRow(`insert into account_quota_cycles (
			activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
			actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
			created_at_ms, updated_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, 'derived', ?, ?, ?) returning id`,
			activationID, sp.key, sp.state, sp.schedStart, sp.schedEnd,
			sp.actStart, sp.actEnd, codexWeekSeconds, sp.endReason, sp.actStart, sp.actStart).Scan(&cid); err != nil {
			t.Fatalf("insert cycle %s: %v", sp.key, err)
		}
		var firstObsID, lastObsID int64
		for j, sn := range sp.snaps {
			restamped := sp.state == "closed" && sn.used > 1
			obsID := insertObsAndSnap(sn.at, cid, sp.schedStart, sp.schedEnd, sn.used, fmt.Sprintf("f%d-%d", i, j), restamped)
			if firstObsID == 0 {
				firstObsID = obsID
			}
			lastObsID = obsID
			lastObsMS = sn.at
		}
		// Real reconcileCycle records the opening observation of the next cycle
		// as the closure witness (last_observation_id) of the closed predecessor.
		if _, err := db.Exec(`update account_quota_cycles set last_observation_id = ? where id = ?`,
			firstObsID, prevCycleID); err != nil {
			t.Fatalf("update predecessor closure witness %d: %v", prevCycleID, err)
		}
		if _, err := db.Exec(`update account_quota_cycles set first_observation_id = ?, last_observation_id = ? where id = ?`,
			firstObsID, lastObsID, cid); err != nil {
			t.Fatalf("update cycle obs %s: %v", sp.key, err)
		}
		prevCycleID = cid
		tailCycleID = cid
	}
	if _, err := db.Exec(`update account_quota_windows set last_seen_at_ms = ? where id = ?`, lastObsMS, windowID); err != nil {
		t.Fatalf("update window last_seen_at_ms: %v", err)
	}

	// Subcase A: While 12/28 is active, read path must self-heal the 5 fragments into one cycle
	// starting at dec28Start, expose 12/27 as previous_cycle, and restore eligible forecasting.
	w1228 := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w1228.CurrentCycle == nil || !w1228.CurrentCycle.ForecastEligible {
		t.Fatalf("self-healed 12/28 current cycle not forecast-eligible: %+v", w1228.CurrentCycle)
	}
	if w1228.CurrentCycle.ActualStartMS != dec28Start {
		t.Fatalf("self-healed 12/28 actual start = %d, want %d", w1228.CurrentCycle.ActualStartMS, dec28Start)
	}
	if w1228.PreviousCycle == nil || w1228.PreviousCycle.ID != cycle1227ID || w1228.PreviousCycle.ActualStartMS != dec27Start {
		t.Fatalf("self-healed 12/28 previous cycle = %+v, want 12/27 id=%d", w1228.PreviousCycle, cycle1227ID)
	}
	if w1228.AccountingCycle == nil || w1228.AccountingCycle.StartMS != dec28Start {
		t.Fatalf("self-healed 12/28 accounting cycle = %+v, want start=%d", w1228.AccountingCycle, dec28Start)
	}
	if w1228.ForecastSegment == nil || !w1228.ForecastSegment.Eligible || w1228.ForecastSegment.UsedPercent != 17 {
		t.Fatalf("self-healed 12/28 forecast segment = %+v, want eligible at 17%%", w1228.ForecastSegment)
	}
	if w1228.AccountingCycle.PreviousPeriod == nil || w1228.AccountingCycle.PreviousPeriod.StartMS != dec27Start ||
		w1228.AccountingCycle.PreviousPeriod.EndMS != dec28Start {
		t.Fatalf("self-healed 12/28 previous period = %+v, want 12/27 [%d, %d)", w1228.AccountingCycle.PreviousPeriod, dec27Start, dec28Start)
	}

	// Subcase B: After genuine 12/29 reset closes tailCycleID and opens 12/29 cycle,
	// both PreviousCycle and AccountingCycle.PreviousPeriod must merge 216..223 into [dec28Start, dec29ResetAt).
	closeObsID := insertObsAndSnap(dec29ResetAt, 0, dec28JitterStart, dec28JitterEnd, 0, "close-1228", false)
	if _, err := db.Exec(`update account_quota_cycles
		set state = 'closed', actual_end_ms = ?, end_reason = 'early_reset', last_observation_id = ?, updated_at_ms = ?
		where id = ?`, dec29ResetAt, closeObsID, dec29ResetAt, tailCycleID); err != nil {
		t.Fatalf("close tail cycle: %v", err)
	}
	var cycle1229ID int64
	if err := db.QueryRow(`insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, duration_seconds, boundary_accuracy, created_at_ms, updated_at_ms
	) values (?, 'cycle-230', 'active', ?, ?, ?, ?, 'derived', ?, ?) returning id`,
		activationID, dec29Start, dec29End, dec29Start, codexWeekSeconds, dec29Start, dec29Start).Scan(&cycle1229ID); err != nil {
		t.Fatalf("insert 12/29 cycle: %v", err)
	}
	obs1229First := insertObsAndSnap(dec29Start, cycle1229ID, dec29Start, dec29End, 0, "1229-0", false)
	obs1229Second := insertObsAndSnap(dec29Start+60_000, cycle1229ID, dec29Start, dec29End, 0, "1229-1", false)
	if _, err := db.Exec(`update account_quota_cycles set first_observation_id = ?, last_observation_id = ? where id = ?`,
		obs1229First, obs1229Second, cycle1229ID); err != nil {
		t.Fatalf("update 12/29 cycle obs: %v", err)
	}
	if _, err := db.Exec(`update account_quota_windows set last_seen_at_ms = ? where id = ?`, dec29Start+60_000, windowID); err != nil {
		t.Fatalf("update window last_seen_at_ms: %v", err)
	}

	w1229 := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w1229.CurrentCycle == nil || w1229.CurrentCycle.ID != cycle1229ID || w1229.CurrentCycle.ActualStartMS != dec29Start {
		t.Fatalf("12/29 current cycle = %+v, want id=%d start=%d", w1229.CurrentCycle, cycle1229ID, dec29Start)
	}
	if w1229.PreviousCycle == nil || w1229.PreviousCycle.ActualStartMS != dec28Start ||
		w1229.PreviousCycle.ActualEndMS == nil || *w1229.PreviousCycle.ActualEndMS != dec29ResetAt {
		t.Fatalf("12/29 previous cycle = %+v, want merged 12/28 [%d, %d)", w1229.PreviousCycle, dec28Start, dec29ResetAt)
	}
	if w1229.AccountingCycle == nil || w1229.AccountingCycle.PreviousPeriod == nil {
		t.Fatalf("12/29 accounting previous period missing: %+v", w1229.AccountingCycle)
	}
	if pp := w1229.AccountingCycle.PreviousPeriod; pp.StartMS != dec28Start || pp.EndMS != dec29ResetAt || pp.EndReason != "early_reset" {
		t.Fatalf("12/29 accounting previous period = %+v, want merged 12/28 [%d, %d) early_reset", pp, dec28Start, dec29ResetAt)
	}
	_ = dec27End
}

func TestCodexReadDoesNotCollapseProgressiveSamePeriodReset(t *testing.T) {
	const dec28Start = quotaLifecycleBaseMS
	const dec28End = dec28Start + codexWeekSeconds*1000
	const splitAt = dec28Start + 2*quotaLifecycleHourMS

	service := newQuotaSnapshotTestService(t, dec28Start+6*quotaLifecycleHourMS)
	writeCodexWeeklyHeader(t, service, dec28Start+1_000, dec28Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+30*60_000, dec28Start, 3)
	writeCodexWeeklyHeader(t, service, dec28Start+60*60_000, dec28Start, 11)
	// Progressive usage (0 -> 3 -> 11) followed by a counter reset to 0 on the same boundary:
	// this is NOT a stale-predecessor spike and must NOT be collapsed.
	writeCodexWeeklyHeader(t, service, splitAt, dec28Start, 0)
	writeCodexWeeklyHeader(t, service, splitAt+30*60_000, dec28Start, 6)

	w := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w.CurrentCycle == nil || w.CurrentCycle.ActualStartMS != splitAt {
		t.Fatalf("progressive split should remain uncollapsed at %d, got %+v", splitAt, w.CurrentCycle)
	}
	if w.PreviousCycle == nil || w.PreviousCycle.ActualStartMS != dec28Start ||
		w.PreviousCycle.ActualEndMS == nil || *w.PreviousCycle.ActualEndMS != splitAt {
		t.Fatalf("progressive split previous cycle = %+v, want [%d, %d)", w.PreviousCycle, dec28Start, splitAt)
	}
}

func TestCodexReadDoesNotCollapseUnwitnessedTwoSampleJumpReset(t *testing.T) {
	const dec28Start = quotaLifecycleBaseMS
	const splitAt = dec28Start + 11*60_000

	service := newQuotaSnapshotTestService(t, dec28Start+3*quotaLifecycleHourMS)
	// Genuine same-deadline reset with only 2 sampled observations (0% -> 11% -> 0%)
	// and NO closed predecessor cycle ending at ~11% must never be falsely collapsed.
	writeCodexWeeklyHeader(t, service, dec28Start+1_000, dec28Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+10*60_000, dec28Start, 11)
	writeCodexWeeklyHeader(t, service, splitAt, dec28Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+20*60_000, dec28Start, 5)

	w := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w.CurrentCycle == nil || w.CurrentCycle.ActualStartMS != splitAt {
		t.Fatalf("unwitnessed 0->11->0 reset should remain uncollapsed at %d, got %+v", splitAt, w.CurrentCycle)
	}
	if w.PreviousCycle == nil || w.PreviousCycle.ActualStartMS != dec28Start ||
		w.PreviousCycle.ActualEndMS == nil || *w.PreviousCycle.ActualEndMS != splitAt {
		t.Fatalf("unwitnessed 0->11->0 previous cycle = %+v, want [%d, %d)", w.PreviousCycle, dec28Start, splitAt)
	}
}

func TestCodexReadDoesNotCollapseAuthoritativeAPIResetMatchingPredecessorCounter(t *testing.T) {
	const dec27Start = quotaLifecycleBaseMS
	const dec28Start = dec27Start + 24*quotaLifecycleHourMS
	const splitAt = dec28Start + 11*60_000

	service := newQuotaSnapshotTestService(t, dec28Start+3*quotaLifecycleHourMS)
	// Previous week closes at 11%.
	writeCodexWeeklyHeader(t, service, dec27Start+1_000, dec27Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start-10_000, dec27Start, 11)

	// New week opens at 0%, then authoritative api_query confirms 11% and subsequently
	// confirms a genuine reset to 1% within 30 minutes: must NEVER be collapsed as
	// response_header stale pollution even though the prior week also ended at 11%.
	writeCodexWeeklyHeader(t, service, dec28Start+500, dec28Start, 0)
	writeCodexInspectionWindows(t, service, dec28Start+10*60_000,
		codexInspectionWindow("weekly", dec28Start, codexWeekSeconds, 11, nil),
	)
	writeCodexInspectionWindows(t, service, splitAt,
		codexInspectionWindow("weekly", dec28Start, codexWeekSeconds, 1, nil),
	)
	writeCodexWeeklyHeader(t, service, dec28Start+20*60_000, dec28Start, 5)

	w := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w.CurrentCycle == nil || w.CurrentCycle.ActualStartMS != splitAt {
		t.Fatalf("authoritative api_query reset was erroneously collapsed: actualStart=%v want=%d", w.CurrentCycle, splitAt)
	}
}

func TestCodexReadDoesNotCollapseFreshNewDeadlineHeaderResetMatchingPredecessorCounter(t *testing.T) {
	const dec27Start = quotaLifecycleBaseMS
	const dec28Start = dec27Start + 24*quotaLifecycleHourMS
	const splitAt = dec28Start + 11*60_000

	service := newQuotaSnapshotTestService(t, dec28Start+3*quotaLifecycleHourMS)
	// Previous week closes at 11%.
	writeCodexWeeklyHeader(t, service, dec27Start+1_000, dec27Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start-10_000, dec27Start, 11)

	// New week opens at 0%, then a FRESH response_header carrying the NEW dec28Start
	// deadline + 14s jitter (which lifecycle canonicalizes to dec28Start, changing its
	// ContentHash vs stored geometry) reports 11% at +10m, followed by a genuine reset
	// to 0% at +11m. Because its ContentHash does NOT match the predecessor dec27Start
	// deadline (±60s), it must NEVER be collapsed as stale pollution.
	writeCodexWeeklyHeader(t, service, dec28Start+500, dec28Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+10*60_000, dec28Start+14_000, 11)
	writeCodexWeeklyHeader(t, service, splitAt, dec28Start, 0)
	writeCodexWeeklyHeader(t, service, dec28Start+20*60_000, dec28Start, 5)

	w := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w.CurrentCycle == nil || w.CurrentCycle.ActualStartMS != splitAt {
		t.Fatalf("fresh jittered new-deadline header reset was erroneously collapsed: actualStart=%v want=%d", w.CurrentCycle, splitAt)
	}
}

func TestCodexReadSelfHealsCombinedFiveHourConcurrentSubwindowStaleFragment(t *testing.T) {
	const prevStart = quotaLifecycleBaseMS
	const prevEnd = prevStart + codexFiveHourSeconds*1000
	const currStart = prevStart + 6*quotaLifecycleHourMS
	const currEnd = currStart + codexFiveHourSeconds*1000
	const fragEnd = currStart + 2*60_000

	service := newQuotaSnapshotTestService(t, currStart+2*quotaLifecycleHourMS)
	// Bootstrap five-hour window paired with weekly (hashed with concurrent_subwindow / weekly).
	writeCodexFiveHourHeader(t, service, prevStart+500, prevStart, 0, nil)
	writeCodexFiveHourHeader(t, service, currStart-10_000, prevStart, 22, nil)

	db := service.store.SQLDB()
	var windowID, activationID, prevCycleID int64
	var accountKey, scopeFP, scopeKind, scopeKey, invScope string
	if err := db.QueryRow(`select w.id, a.id, c.id, w.account_key, w.scope_fingerprint,
			w.model_scope_kind, w.model_scope_key, w.inventory_scope_key
		from account_quota_windows w
		join account_quota_window_activations a on a.window_id = w.id
		join account_quota_cycles c on c.activation_id = a.id
		where w.provider_window_id = 'five-hour' limit 1`).Scan(
		&windowID, &activationID, &prevCycleID, &accountKey, &scopeFP,
		&scopeKind, &scopeKey, &invScope); err != nil {
		t.Fatalf("read bootstrap five-hour window: %v", err)
	}
	if _, err := db.Exec(`update account_quota_cycles
		set state = 'closed', actual_end_ms = ?, end_reason = 'early_reset', updated_at_ms = ?
		where id = ?`, currStart, currStart, prevCycleID); err != nil {
		t.Fatalf("close prev five-hour cycle: %v", err)
	}

	insertFiveHour := func(obsAtMS, cycleID int64, used float64, tag string, restampedFromPrev bool) int64 {
		t.Helper()
		var obsID int64
		if err := db.QueryRow(`insert into account_quota_observations (
			observation_hash, account_key, provider, source, source_observation_id,
			inventory_scope_key, inventory_mode, observed_at_ms, window_count,
			lifecycle_applied, created_at_ms
		) values (?, ?, 'codex', 'response_header', ?, ?, 'delta', ?, 2, 1, ?) returning id`,
			"fh-hash-"+tag, accountKey, "fh-req-"+tag, invScope, obsAtMS, obsAtMS).Scan(&obsID); err != nil {
			t.Fatalf("insert fh obs %s: %v", tag, err)
		}
		origStart, origEnd := currStart, currEnd
		if restampedFromPrev {
			origStart = prevStart + 8_421
			origEnd = prevEnd + 8_421
		}
		rem := 100 - used
		dur := int64(codexFiveHourSeconds)
		contentHash := model.QuotaSnapshotContentHash(model.AccountQuotaSnapshot{
			ProviderWindowID:    "five-hour",
			WindowKind:          "five-hour",
			WindowMode:          "fixed",
			ModelScopeKind:      scopeKind,
			ModelScopeKey:       scopeKey,
			ScopeFingerprint:    scopeFP,
			InventoryScopeKey:   invScope,
			RelationshipKind:    "concurrent_subwindow",
			ContainerWindowID:   "weekly",
			Source:              "response_header",
			SourceObservationID: "fh-req-" + tag,
			BoundaryAccuracy:    "derived",
			CycleStartMS:        &origStart,
			CycleEndMS:          &origEnd,
			DurationSeconds:     &dur,
			UsedPercent:         &used,
			RemainingPercent:    &rem,
		})
		if _, err := db.Exec(`insert into account_quota_snapshots (
			observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			scope_fingerprint, content_hash, source, source_observation_id, observed_at_ms,
			boundary_accuracy, cycle_start_ms, cycle_end_ms, duration_seconds,
			used_percent, remaining_percent, created_at_ms
		) values (?, ?, ?, ?, ?, 'codex', 'five-hour', 'five-hour', 'fixed', ?, ?,
			?, ?, 'response_header', ?, ?, 'derived', ?, ?, ?, ?, ?, ?)`,
			obsID, windowID, activationID, cycleID, accountKey,
			scopeKind, scopeKey,
			scopeFP, contentHash, "fh-req-"+tag, obsAtMS,
			currStart, currEnd, codexFiveHourSeconds, used, rem, obsAtMS); err != nil {
			t.Fatalf("insert fh snap %s: %v", tag, err)
		}
		return obsID
	}

	var fragID, tailID int64
	if err := db.QueryRow(`insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
		created_at_ms, updated_at_ms
	) values (?, 'fh-frag', 'closed', ?, ?, ?, ?, ?, 'derived', 'early_reset', ?, ?) returning id`,
		activationID, currStart, currEnd, currStart, fragEnd, codexFiveHourSeconds, currStart, fragEnd).Scan(&fragID); err != nil {
		t.Fatalf("insert fh frag: %v", err)
	}
	if err := db.QueryRow(`insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, duration_seconds, boundary_accuracy, created_at_ms, updated_at_ms
	) values (?, 'fh-tail', 'active', ?, ?, ?, ?, 'derived', ?, ?) returning id`,
		activationID, currStart, currEnd, fragEnd, codexFiveHourSeconds, fragEnd, fragEnd).Scan(&tailID); err != nil {
		t.Fatalf("insert fh tail: %v", err)
	}
	f0 := insertFiveHour(currStart+421, fragID, 0, "f0", false)
	_ = insertFiveHour(currStart+40_421, fragID, 22, "f1", true)
	t0 := insertFiveHour(fragEnd, tailID, 0, "t0", false)
	t1 := insertFiveHour(currStart+quotaLifecycleHourMS, tailID, 15, "t1", false)

	if _, err := db.Exec(`update account_quota_cycles set last_observation_id = ? where id = ?`, f0, prevCycleID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update account_quota_cycles set first_observation_id = ?, last_observation_id = ? where id = ?`, f0, t0, fragID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update account_quota_cycles set first_observation_id = ?, last_observation_id = ? where id = ?`, t0, t1, tailID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update account_quota_windows set last_seen_at_ms = ? where id = ?`, currStart+quotaLifecycleHourMS, windowID); err != nil {
		t.Fatal(err)
	}

	w := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if w.CurrentCycle == nil || !w.CurrentCycle.ForecastEligible || w.CurrentCycle.ActualStartMS != currStart {
		t.Fatalf("combined five-hour concurrent_subwindow fragment failed to self-heal: %+v", w.CurrentCycle)
	}
	if w.AccountingCycle == nil || w.AccountingCycle.StartMS != currStart || w.ForecastSegment == nil || !w.ForecastSegment.Eligible {
		t.Fatalf("combined five-hour forecast/accounting not restored: acc=%+v fc=%+v", w.AccountingCycle, w.ForecastSegment)
	}
}

func TestCodexReadDoesNotCollapseOverlappingToleranceFreshHeaderReset(t *testing.T) {
	// Predecessor deadline T, current deadline T+90s (overlapping ±60s tolerances).
	// A fresh header at T+55s lies inside BOTH tolerances (35s from current, 55s from prev),
	// so the writer legitimately accepts it into the current cycle and canonicalizes it to T+90s.
	// Read-side self-heal MUST reject it because recoveredEnd (T+55s) is NOT < currentEnd - 60s (T+30s).
	const baseStart = quotaLifecycleBaseMS
	const nextStart = baseStart + 90_000
	const splitAt = baseStart + 150_000

	service := newQuotaSnapshotTestService(t, baseStart+3*quotaLifecycleHourMS)
	writeCodexWeeklyHeader(t, service, baseStart+1_000, baseStart, 0)
	writeCodexWeeklyHeader(t, service, baseStart+60_000, baseStart, 11)

	// Open new period at +90.5s with schedule T+90s, then fresh 11% header with T+55s
	// (within 35s of current T+90s), then genuine reset to 0% at +150s.
	writeCodexWeeklyHeader(t, service, baseStart+90_500, nextStart, 0)
	writeCodexWeeklyHeader(t, service, baseStart+120_000, baseStart+55_000, 11)
	writeCodexWeeklyHeader(t, service, splitAt, nextStart, 0)
	writeCodexWeeklyHeader(t, service, baseStart+200_000, nextStart, 5)

	w := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if w.CurrentCycle == nil || w.CurrentCycle.ActualStartMS != splitAt {
		t.Fatalf("overlapping-tolerance fresh header reset was erroneously collapsed: actualStart=%v want=%d", w.CurrentCycle, splitAt)
	}
}
