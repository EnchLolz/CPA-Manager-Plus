package quotasnapshot_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	quotasnapshot "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func insertRepoQuotaObservation(
	t *testing.T,
	st *store.Store,
	accountKey, provider, observationID, inventoryScopeKey, inventoryMode string,
	observedAtMS int64,
	lifecycleApplied bool,
	windows []model.AccountQuotaSnapshot,
	removed []model.AccountQuotaWindowRemoval,
) int64 {
	t.Helper()
	ctx := context.Background()
	write := model.AccountQuotaObservationWrite{
		Observation: model.AccountQuotaObservation{
			ObservationHash:     accountKey + ":" + provider + ":" + observationID,
			AccountKey:          accountKey,
			Provider:            provider,
			Source:              "api_query",
			SourceObservationID: observationID,
			InventoryScopeKey:   inventoryScopeKey,
			InventoryMode:       inventoryMode,
			ObservedAtMS:        observedAtMS,
			WindowCount:         len(windows),
			CreatedAtMS:         observedAtMS,
		},
		Snapshots: windows,
		Removed:   removed,
	}
	for i := range write.Snapshots {
		if write.Snapshots[i].AccountKey == "" {
			write.Snapshots[i].AccountKey = accountKey
		}
		if write.Snapshots[i].Provider == "" {
			write.Snapshots[i].Provider = provider
		}
		if write.Snapshots[i].Source == "" {
			write.Snapshots[i].Source = "api_query"
		}
		if write.Snapshots[i].SourceObservationID == "" {
			write.Snapshots[i].SourceObservationID = observationID
		}
		if write.Snapshots[i].InventoryScopeKey == "" {
			write.Snapshots[i].InventoryScopeKey = inventoryScopeKey
		}
		if write.Snapshots[i].ObservedAtMS == 0 {
			write.Snapshots[i].ObservedAtMS = observedAtMS
		}
		if write.Snapshots[i].CreatedAtMS == 0 {
			write.Snapshots[i].CreatedAtMS = observedAtMS
		}
		if write.Snapshots[i].ScopeFingerprint == "" {
			write.Snapshots[i].ScopeFingerprint = quotasnapshot.ScopeFingerprint(
				write.Snapshots[i].ModelScopeKind,
				write.Snapshots[i].ModelScopeKey,
				nil,
			)
		}
		if write.Snapshots[i].ContentHash == "" {
			write.Snapshots[i].ContentHash = observationID + ":" + write.Snapshots[i].ProviderWindowID
		}
	}
	if err := st.QuotaSnapshots.InsertObservationWrites(ctx, []model.AccountQuotaObservationWrite{write}); err != nil {
		t.Fatalf("insert observation %s: %v", observationID, err)
	}
	var obsID int64
	if err := st.SQLDB().QueryRowContext(ctx,
		`select id from account_quota_observations where observation_hash = ?`,
		write.Observation.ObservationHash,
	).Scan(&obsID); err != nil {
		t.Fatalf("lookup observation %s: %v", observationID, err)
	}
	if !lifecycleApplied {
		if _, err := st.SQLDB().ExecContext(ctx,
			`update account_quota_observations set lifecycle_applied = 0 where id = ?`,
			obsID,
		); err != nil {
			t.Fatalf("mark observation %s unapplied: %v", observationID, err)
		}
	}
	return obsID
}

func TestListEligibleClosedCyclesByWindow(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.RunDerivedStartupMaintenance(ctx); err != nil {
		t.Fatalf("run derived startup maintenance: %v", err)
	}

	empty, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty lookup = %#v, err=%v; want empty map, nil", empty, err)
	}
	nonPositive, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{
		{WindowID: 0, CanonicalCurrentStartMS: 5_000},
		{WindowID: -5, CanonicalCurrentStartMS: 5_000},
		{WindowID: 1, CanonicalCurrentStartMS: 0},
		{WindowID: 1, CanonicalCurrentStartMS: 5_000, ValidFromMS: new(int64(200)), ValidUntilMS: new(int64(100))},
	})
	if err != nil || len(nonPositive) != 0 {
		t.Fatalf("invalid queries lookup = %#v, err=%v; want empty map, nil", nonPositive, err)
	}

	// Normal account with two closed cycles (older scheduled, newer window_removed) and no open cycle.
	const normalAccount = "account-normal"
	insertRepoQuotaObservation(t, st, normalAccount, "codex", "obs-1", "codex:rate-limits", "partial", 1_100, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(1_000)),
			CycleEndMS:       new(int64(2_000)),
			DurationSeconds:  new(int64(1)),
			UsedPercent:      new(float64(20)),
		}}, nil)
	insertRepoQuotaObservation(t, st, normalAccount, "codex", "obs-2", "codex:rate-limits", "partial", 2_100, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(2_000)),
			CycleEndMS:       new(int64(3_000)),
			DurationSeconds:  new(int64(1)),
			UsedPercent:      new(float64(30)),
		}}, nil)
	insertRepoQuotaObservation(t, st, normalAccount, "codex", "obs-3", "codex:rate-limits", "delta", 2_500, true,
		nil, []model.AccountQuotaWindowRemoval{{
			ProviderWindowID: "weekly",
			ModelScopeKind:   "all",
			ScopeFingerprint: quotasnapshot.ScopeFingerprint("all", "", nil),
		}})

	states, err := st.QuotaSnapshots.ListWindowStates(ctx, normalAccount, "codex")
	if err != nil {
		t.Fatalf("list window states: %v", err)
	}
	if len(states) != 1 || states[0].CurrentCycle != nil {
		t.Fatalf("expected 1 inactive window with nil CurrentCycle, got %#v", states)
	}
	normalWindowID := states[0].ID

	// Add a newer mode_changed closed cycle on the same activation; it must be excluded.
	if _, err := st.SQLDB().ExecContext(ctx, `insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
		created_at_ms, updated_at_ms
	) values (?, 'mode-barrier', 'closed', 3000, 4000, 3000, 3100, 1, 'exact', 'mode_changed', 3100, 3100)`,
		states[0].ActivationID,
	); err != nil {
		t.Fatalf("insert mode_changed cycle: %v", err)
	}

	// Legacy codex workspace account window must be excluded by SQL filter.
	const legacyWorkspaceKey = "usage-account-history:3:codex-account:636f646578:7773"
	if _, err := st.SQLDB().ExecContext(ctx, `insert into account_quota_windows (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, scope_fingerprint, inventory_scope_key,
		availability, generation, first_seen_at_ms, last_seen_at_ms, created_at_ms, updated_at_ms
	) values (?, 'codex', 'weekly', 'weekly', 'fixed', 'all', 'fp', 'codex:rate-limits', 'inactive', 1, 1000, 2000, 1000, 2000)`,
		legacyWorkspaceKey,
	); err != nil {
		t.Fatalf("insert legacy window: %v", err)
	}
	var legacyWindowID int64
	if err := st.SQLDB().QueryRowContext(ctx,
		`select id from account_quota_windows where account_key = ?`, legacyWorkspaceKey,
	).Scan(&legacyWindowID); err != nil {
		t.Fatalf("lookup legacy window id: %v", err)
	}
	res, err := st.SQLDB().ExecContext(ctx, `insert into account_quota_window_activations (
		window_id, generation, status, activated_at_ms, deactivated_at_ms,
		activation_accuracy, deactivation_reason, created_at_ms, updated_at_ms
	) values (?, 1, 'inactive', 1000, 2000, 'exact', 'window_removed', 1000, 2000)`, legacyWindowID)
	if err != nil {
		t.Fatalf("insert legacy activation: %v", err)
	}
	legacyActivationID, _ := res.LastInsertId()
	if _, err := st.SQLDB().ExecContext(ctx, `insert into account_quota_cycles (
		activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
		actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
		created_at_ms, updated_at_ms
	) values (?, 'legacy-cycle', 'closed', 1000, 2000, 1000, 2000, 1, 'exact', 'scheduled', 1000, 2000)`,
		legacyActivationID,
	); err != nil {
		t.Fatalf("insert legacy cycle: %v", err)
	}

	// Reactivated window (generation 2 has no cycles, generation 1 has a closed cycle):
	// fence must stay on w.generation (generation 2) and return no cycle.
	const reactivatedAccount = "account-reactivated"
	insertRepoQuotaObservation(t, st, reactivatedAccount, "codex", "react-1", "codex:rate-limits", "partial", 1_100, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(1_000)),
			CycleEndMS:       new(int64(2_000)),
			DurationSeconds:  new(int64(1)),
			UsedPercent:      new(float64(10)),
		}}, nil)
	reactStates, err := st.QuotaSnapshots.ListWindowStates(ctx, reactivatedAccount, "codex")
	if err != nil || len(reactStates) != 1 {
		t.Fatalf("list reactivated states: %#v err=%v", reactStates, err)
	}
	if _, err := st.SQLDB().ExecContext(ctx, `update account_quota_cycles set state='closed', actual_end_ms=2000, end_reason='scheduled' where activation_id=?`, reactStates[0].ActivationID); err != nil {
		t.Fatalf("close gen1 cycle: %v", err)
	}
	if _, err := st.SQLDB().ExecContext(ctx, `update account_quota_window_activations set status='inactive', deactivated_at_ms=2000 where id=?`, reactStates[0].ActivationID); err != nil {
		t.Fatalf("deactivate gen1 activation: %v", err)
	}
	if _, err := st.SQLDB().ExecContext(ctx, `update account_quota_windows set generation=2 where id=?`, reactStates[0].ID); err != nil {
		t.Fatalf("bump generation: %v", err)
	}
	if _, err := st.SQLDB().ExecContext(ctx, `insert into account_quota_window_activations (
		window_id, generation, status, activated_at_ms, activation_accuracy, created_at_ms, updated_at_ms
	) values (?, 2, 'active', 3000, 'exact', 3000, 3000)`, reactStates[0].ID); err != nil {
		t.Fatalf("insert gen2 activation: %v", err)
	}

	// When canonicalCurrentStartMS = 2_800, the mode_changed barrier at 3_100 is after cutoff
	// so cycle [2_000, 2_500) is returned.
	got, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{
		{WindowID: normalWindowID, CanonicalCurrentStartMS: 2_800, ValidFromMS: new(int64(1_500)), ValidUntilMS: new(int64(2_600))},
		{WindowID: normalWindowID, CanonicalCurrentStartMS: 5_000},
		{WindowID: legacyWindowID, CanonicalCurrentStartMS: 5_000},
		{WindowID: reactStates[0].ID, CanonicalCurrentStartMS: 5_000},
		{WindowID: 0, CanonicalCurrentStartMS: 5_000},
		{WindowID: -1, CanonicalCurrentStartMS: 5_000},
	})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d cycles (%#v), want 1 (normalWindowID only)", len(got), got)
	}
	cycle, ok := got[normalWindowID]
	if !ok {
		t.Fatalf("missing normalWindowID in %#v", got)
	}
	if cycle.ActualStartMS != 2_000 || cycle.EndReason != "window_removed" || cycle.ActualEndMS == nil || *cycle.ActualEndMS != 2_500 {
		t.Fatalf("unexpected eligible closed cycle = %#v", cycle)
	}

	// When canonicalCurrentStartMS = 3_500 (>= mode_changed barrier end 3_100), older closed
	// cycles in the same activation must be blocked by the mode_changed barrier.
	blocked, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{
		{WindowID: normalWindowID, CanonicalCurrentStartMS: 3_500},
	})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow blocked: %v", err)
	}
	if len(blocked) != 0 {
		t.Fatalf("expected mode_changed barrier to block older cycles, got %#v", blocked)
	}

	// Ineligible newer closed cycles (>= canonicalStart, > validUntilMS, or excluded key) must
	// NOT hide an eligible older closed cycle.
	const filterAccount = "account-filter"
	insertRepoQuotaObservation(t, st, filterAccount, "codex", "f-1", "codex:rate-limits", "partial", 1_100, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(1_000)),
			CycleEndMS:       new(int64(2_000)),
			DurationSeconds:  new(int64(1)),
			UsedPercent:      new(float64(10)),
		}}, nil)
	insertRepoQuotaObservation(t, st, filterAccount, "codex", "f-2", "codex:rate-limits", "partial", 2_100, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(2_000)),
			CycleEndMS:       new(int64(3_000)),
			DurationSeconds:  new(int64(1)),
			UsedPercent:      new(float64(20)),
		}}, nil)
	insertRepoQuotaObservation(t, st, filterAccount, "codex", "f-3", "codex:rate-limits", "partial", 3_100, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(3_000)),
			CycleEndMS:       new(int64(4_000)),
			DurationSeconds:  new(int64(1)),
			UsedPercent:      new(float64(30)),
		}}, nil)
	insertRepoQuotaObservation(t, st, filterAccount, "codex", "f-4", "codex:rate-limits", "delta", 3_500, true,
		nil, []model.AccountQuotaWindowRemoval{{
			ProviderWindowID: "weekly",
			ModelScopeKind:   "all",
			ScopeFingerprint: quotasnapshot.ScopeFingerprint("all", "", nil),
		}})
	filterStates, err := st.QuotaSnapshots.ListWindowStates(ctx, filterAccount, "codex")
	if err != nil || len(filterStates) != 1 {
		t.Fatalf("list filter states: %#v err=%v", filterStates, err)
	}
	// Cycle [2_000, 3_000) was confirmed closed at 3_100. Allow it exactly at
	// the observation cutoff, and exclude later closures before ranking.
	filtered, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{
		{
			WindowID:                filterStates[0].ID,
			CanonicalCurrentStartMS: 2_500,
			ValidFromMS:             new(int64(1_500)),
			ValidUntilMS:             new(int64(3_100)),
		},
	})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow filtered: %v", err)
	}
	if c, ok := filtered[filterStates[0].ID]; !ok || c.ActualStartMS != 2_000 {
		t.Fatalf("expected cycle starting at 2_000, got %#v", filtered)
	}
	// At 2_100 only [1_000, 2_000) was confirmed closed, even though the next cycle had started.
	fallthroughGot, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{
		{
			WindowID:                filterStates[0].ID,
			CanonicalCurrentStartMS: 4_000,
			ValidFromMS:             new(int64(1_500)),
			ValidUntilMS:             new(int64(2_100)),
		},
	})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow fallthrough: %v", err)
	}
	if c, ok := fallthroughGot[filterStates[0].ID]; !ok || c.ActualStartMS != 1_000 {
		t.Fatalf("expected eligible older cycle starting at 1_000, got %#v", fallthroughGot)
	}
	// validFromMS=3_600 excludes all cycles ending strictly before 3_600.
	beforeEra, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{
		{
			WindowID:                filterStates[0].ID,
			CanonicalCurrentStartMS: 4_000,
			ValidFromMS:             new(int64(3_600)),
		},
	})
	if err != nil || len(beforeEra) != 0 {
		t.Fatalf("expected empty result for cycles ending before validFromMS, got %#v err=%v", beforeEra, err)
	}

	// Verify query plan references idx_quota_cycles_history once derived indexes exist.
	planRows, err := st.SQLDB().QueryContext(ctx, `explain query plan
		select w.id, c.id
		from account_quota_windows w
		join account_quota_window_activations a on a.window_id = w.id and a.generation = w.generation
		join account_quota_cycles c on c.id = (
			select candidate.id
			from account_quota_cycles candidate
			where candidate.activation_id = a.id
				and candidate.actual_end_ms is not null
				and candidate.actual_end_ms > candidate.actual_start_ms
				and candidate.actual_start_ms > 0
				and candidate.actual_start_ms < ?
				and coalesce(candidate.end_reason, '') <> 'mode_changed'
				and candidate.actual_start_ms <= ?
				and candidate.actual_end_ms >= ?
				and not exists (
					select 1 from account_quota_cycles barrier
					where barrier.activation_id = candidate.activation_id
						and barrier.end_reason = 'mode_changed'
						and barrier.actual_end_ms is not null
						and barrier.actual_end_ms >= candidate.actual_start_ms
						and barrier.actual_end_ms <= ?
				)
			order by candidate.actual_start_ms desc, candidate.id desc
			limit 1
		)
		where w.id = ? and not (instr(coalesce(w.account_key, ''), ':codex-account:') > 0)`,
		2_800, 2_600, 1_500, 2_800, normalWindowID)
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer planRows.Close()
	var planDetails []string
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		planDetails = append(planDetails, detail)
	}
	if !strings.Contains(strings.Join(planDetails, "\n"), "idx_quota_cycles_history") {
		t.Fatalf("expected query plan to use idx_quota_cycles_history, got:\n%s", strings.Join(planDetails, "\n"))
	}
}

func TestLatestCompleteObservationAtByInventoryScope(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.RunDerivedStartupMaintenance(ctx); err != nil {
		t.Fatalf("run derived startup maintenance: %v", err)
	}

	empty, err := st.QuotaSnapshots.LatestCompleteObservationAtByInventoryScope(ctx, "", "xai")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty lookup = %#v, err=%v", empty, err)
	}

	const account = "account-xai"
	insertRepoQuotaObservation(t, st, account, "xai", "c1", "xai:quota-windows", "complete", 1_000, true, nil, nil)
	insertRepoQuotaObservation(t, st, account, "xai", "c2", "xai:quota-windows", "complete", 2_000, true, nil, nil)
	insertRepoQuotaObservation(t, st, account, "xai", "p1", "xai:quota-windows", "partial", 3_000, true, nil, nil)
	insertRepoQuotaObservation(t, st, account, "xai", "d1", "xai:quota-windows", "delta", 4_000, true, nil, nil)
	insertRepoQuotaObservation(t, st, account, "xai", "u1", "xai:quota-windows", "complete", 5_000, false, nil, nil)
	insertRepoQuotaObservation(t, st, account, "xai", "f1", "xai:included-free", "complete", 1_500, true, nil, nil)

	// Legacy codex workspace observations must never be returned.
	const legacyKey = "usage-account-history:3:codex-account:636f646578:7773"
	insertRepoQuotaObservation(t, st, legacyKey, "codex", "leg-1", "codex:rate-limits", "complete", 9_000, true, nil, nil)

	got, err := st.QuotaSnapshots.LatestCompleteObservationAtByInventoryScope(ctx, " "+account+" ", " xai ")
	if err != nil {
		t.Fatalf("LatestCompleteObservationAtByInventoryScope: %v", err)
	}
	if len(got) != 2 || got["xai:quota-windows"] != 2_000 || got["xai:included-free"] != 1_500 {
		t.Fatalf("unexpected watermarks = %#v", got)
	}

	legacyGot, err := st.QuotaSnapshots.LatestCompleteObservationAtByInventoryScope(ctx, legacyKey, "codex")
	if err != nil {
		t.Fatalf("legacy LatestCompleteObservationAtByInventoryScope: %v", err)
	}
	if len(legacyGot) != 0 {
		t.Fatalf("legacy codex workspace watermark must be excluded, got %#v", legacyGot)
	}
	planRows, err := st.SQLDB().QueryContext(ctx, `explain query plan
		select inventory_scope_key, max(observed_at_ms)
		from account_quota_observations
		where account_key = ? and provider = ?
			and lifecycle_applied = 1
			and inventory_mode = 'complete'
			and not (instr(coalesce(account_key, ''), ':codex-account:') > 0)
		group by inventory_scope_key`, account, "xai")
	if err != nil {
		t.Fatalf("explain watermark query plan: %v", err)
	}
	defer planRows.Close()
	var planDetails []string
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan watermark plan: %v", err)
		}
		planDetails = append(planDetails, detail)
	}
	planText := strings.Join(planDetails, "\n")
	if (!strings.Contains(planText, "idx_quota_observations_lifecycle_watermark") &&
		!strings.Contains(planText, "idx_quota_observations_inventory")) ||
		strings.Contains(planText, "TEMP B-TREE") {
		t.Fatalf("expected watermark query plan to use indexed (account_key, provider, inventory_scope_key) scan without temp b-tree, got:\n%s", planText)
	}

	bounded, err := st.QuotaSnapshots.LatestCompleteObservationAtByInventoryScopeBounded(
		ctx, account, "xai", new(int64(500)), new(int64(1_600)),
	)
	if err != nil {
		t.Fatalf("LatestCompleteObservationAtByInventoryScopeBounded: %v", err)
	}
	if len(bounded) != 2 || bounded["xai:quota-windows"] != 1_000 || bounded["xai:included-free"] != 1_500 {
		t.Fatalf("unexpected bounded watermarks = %#v", bounded)
	}
	emptyInverted, err := st.QuotaSnapshots.LatestCompleteObservationAtByInventoryScopeBounded(
		ctx, account, "xai", new(int64(2_000)), new(int64(1_000)),
	)
	if err != nil || len(emptyInverted) != 0 {
		t.Fatalf("inverted bounded watermarks = %#v, err=%v; want empty, nil", emptyInverted, err)
	}
}

func TestListCandidatesBoundedFiltersBeforeRanking(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const account = "account-bounded"
	// Insert 1 in-era poll followed by 10 post-cutoff polls on the same window/source.
	insertRepoQuotaObservation(t, st, account, "codex", "in-era", "codex:rate-limits", "partial", 100_000, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly",
			WindowKind:       "weekly",
			WindowMode:       "fixed",
			ModelScopeKind:   "all",
			BoundaryAccuracy: "exact",
			CycleStartMS:     new(int64(90_000)),
			CycleEndMS:       new(int64(200_000)),
			DurationSeconds:  new(int64(110)),
			UsedPercent:      new(float64(17)),
		}}, nil)
	for i := 1; i <= 10; i++ {
		ts := int64(200_000 + i*1_000)
		insertRepoQuotaObservation(t, st, account, "codex", "post-"+string(rune('a'+i-1)), "codex:rate-limits", "partial", ts, true,
			[]model.AccountQuotaSnapshot{{
				ProviderWindowID: "weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				BoundaryAccuracy: "exact",
				CycleStartMS:     new(int64(200_000)),
				CycleEndMS:       new(int64(350_000)),
				DurationSeconds:  new(int64(150)),
				UsedPercent:      new(float64(float64(50 + i))),
			}}, nil)
	}

	// Unbounded ListCandidates keeps only the 8 newest polls per source, hiding the in-era poll.
	unbounded, err := st.QuotaSnapshots.ListCandidates(ctx, account, "codex", 100)
	if err != nil {
		t.Fatalf("ListCandidates: %v", err)
	}
	if len(unbounded) != 8 {
		t.Fatalf("unbounded count = %d, want 8", len(unbounded))
	}
	for _, c := range unbounded {
		if c.ObservedAtMS == 100_000 {
			t.Fatalf("unexpected in-era candidate in top-8 unbounded results: %#v", c)
		}
	}

	// Bounded ListCandidates filters observed_at_ms before row_number() ranking and returns the in-era poll.
	bounded, err := st.QuotaSnapshots.ListCandidatesBounded(
		ctx, account, "codex", new(int64(50_000)), new(int64(150_000)), 100,
	)
	if err != nil {
		t.Fatalf("ListCandidatesBounded: %v", err)
	}
	if len(bounded) != 1 || bounded[0].ObservedAtMS != 100_000 || bounded[0].UsedPercent == nil || *bounded[0].UsedPercent != 17 {
		t.Fatalf("bounded = %#v, want single in-era snapshot at 100000 (17%%)", bounded)
	}

	inverted, err := st.QuotaSnapshots.ListCandidatesBounded(
		ctx, account, "codex", new(int64(200_000)), new(int64(100_000)), 100,
	)
	if err != nil || len(inverted) != 0 {
		t.Fatalf("inverted bounded = %#v, err=%v; want empty, nil", inverted, err)
	}
}

func TestListWindowStatesAsOf(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.RunDerivedStartupMaintenance(ctx); err != nil {
		t.Fatalf("run derived startup maintenance: %v", err)
	}

	const account = "account-asof"
	const cutoff = int64(200_000)

	// Inverted bounds return empty slice without querying rows.
	inverted, err := st.QuotaSnapshots.ListWindowStatesAsOf(ctx, account, "codex", new(int64(250_000)), new(int64(200_000)))
	if err != nil || len(inverted) != 0 {
		t.Fatalf("inverted ListWindowStatesAsOf = %#v, err=%v; want empty, nil", inverted, err)
	}

	scopeFP := quotasnapshot.ScopeFingerprint("all", "", nil)
	// Window 1: observed in-era at 100k (cycle [90k, 500k)), deactivated in-era at 160k,
	// then reactivated post-cutoff at 250k with a backdated activation start of 180k.
	insertRepoQuotaObservation(t, st, account, "codex", "asof-1", "codex:rate-limits", "partial", 100_000, true,
		[]model.AccountQuotaSnapshot{
			{
				ProviderWindowID: "w-reactivated", WindowKind: "weekly", WindowMode: "fixed",
				ModelScopeKind: "all", BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)),
				UsedPercent: new(float64(10)),
			},
			{
				ProviderWindowID: "w-rollover", WindowKind: "weekly", WindowMode: "fixed",
				ModelScopeKind: "all", BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(170_000)), DurationSeconds: new(int64(120)),
				UsedPercent: new(float64(20)),
			},
			{
				ProviderWindowID: "w-post-deact", WindowKind: "weekly", WindowMode: "fixed",
				ModelScopeKind: "all", BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)),
				UsedPercent: new(float64(30)),
			},
			{
				ProviderWindowID: "w-post-pending", WindowKind: "weekly", WindowMode: "fixed",
				ModelScopeKind: "all", BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)),
				UsedPercent: new(float64(40)),
			},
			{
				ProviderWindowID: "w-in-era-pending", WindowKind: "weekly", WindowMode: "fixed",
				ModelScopeKind: "all", BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)),
				UsedPercent: new(float64(50)),
			},
			{
				ProviderWindowID: "w-prev-barrier", WindowKind: "weekly", WindowMode: "fixed",
				ModelScopeKind: "all", BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(120_000)), DurationSeconds: new(int64(70)),
				UsedPercent: new(float64(15)),
			},
			{
				ProviderWindowID: "w-closed-in-era", WindowKind: "weekly", WindowMode: "fixed",
				ModelScopeKind: "all", BoundaryAccuracy: "exact",
				CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(150_000)), DurationSeconds: new(int64(100)),
				UsedPercent: new(float64(18)),
			},
		}, nil)

	// Advance w-prev-barrier to a second cycle starting at 120k (after we mark cycle 1 mode_changed below).
	insertRepoQuotaObservation(t, st, account, "codex", "asof-prev-2", "codex:rate-limits", "delta", 130_000, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "w-prev-barrier", WindowKind: "weekly", WindowMode: "fixed",
			ModelScopeKind: "all", BoundaryAccuracy: "exact",
			CycleStartMS: new(int64(120_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(380)),
			UsedPercent: new(float64(25)),
		}}, nil)
	if _, err := st.SQLDB().ExecContext(ctx, `update account_quota_cycles
		set end_reason = 'mode_changed'
		where actual_start_ms = 50000 and actual_end_ms is not null
			and activation_id in (
				select a.id from account_quota_window_activations a
				join account_quota_windows w on w.id = a.window_id
				where w.account_key = ? and w.provider_window_id = 'w-prev-barrier'
			)`, account); err != nil {
		t.Fatalf("mark mode_changed barrier: %v", err)
	}

	// In-era deactivation of w-reactivated at 160k.
	insertRepoQuotaObservation(t, st, account, "codex", "asof-deact", "codex:rate-limits", "delta", 160_000, true,
		nil, []model.AccountQuotaWindowRemoval{{ProviderWindowID: "w-reactivated", ModelScopeKind: "all", ScopeFingerprint: scopeFP}})

	// In-era complete observation at 180k omits w-in-era-pending -> pending_absent with missing_since_ms = 180k.
	insertRepoQuotaObservation(t, st, account, "codex", "asof-complete-180", "codex:rate-limits", "complete", 180_000, true,
		[]model.AccountQuotaSnapshot{
			{ProviderWindowID: "w-rollover", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(170_000)), DurationSeconds: new(int64(120)), UsedPercent: new(float64(21))},
			{ProviderWindowID: "w-post-deact", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(31))},
			{ProviderWindowID: "w-post-pending", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(90_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(410)), UsedPercent: new(float64(41))},
			{ProviderWindowID: "w-prev-barrier", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(120_000)), CycleEndMS: new(int64(500_000)), DurationSeconds: new(int64(380)), UsedPercent: new(float64(26))},
			{ProviderWindowID: "w-closed-in-era", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(50_000)), CycleEndMS: new(int64(150_000)), DurationSeconds: new(int64(100)), UsedPercent: new(float64(18))},
		}, nil)

	// Remove w-post-deact after the cutoff, without confirming any pending absence yet.
	insertRepoQuotaObservation(t, st, account, "codex", "asof-deact-220", "codex:rate-limits", "delta", 220_000, true,
		nil, []model.AccountQuotaWindowRemoval{{ProviderWindowID: "w-post-deact", ModelScopeKind: "all", ScopeFingerprint: scopeFP}})
	// Close w-closed-in-era cycle at 150k while leaving its activation alive so CurrentCycle=nil, PreviousCycle=cycle1.
	if _, err := st.SQLDB().ExecContext(ctx, `update account_quota_cycles
		set state = 'closed', actual_end_ms = 150000, end_reason = 'scheduled'
		where activation_id in (
			select a.id from account_quota_window_activations a
			join account_quota_windows w on w.id = a.window_id
			where w.account_key = ? and w.provider_window_id = 'w-closed-in-era'
		)`, account); err != nil {
		t.Fatalf("close w-closed-in-era cycle: %v", err)
	}

	// This complete observation reactivates one window and rolls another over,
	// both with a reported start of 180k. It confirms w-in-era-pending absent
	// effective at 180k, and marks w-post-pending absent for the first time.
	insertRepoQuotaObservation(t, st, account, "codex", "asof-post-250", "codex:rate-limits", "complete", 250_000, true,
		[]model.AccountQuotaSnapshot{
			{ProviderWindowID: "w-reactivated", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(180_000)), CycleEndMS: new(int64(580_000)), DurationSeconds: new(int64(400)), UsedPercent: new(float64(1))},
			{ProviderWindowID: "w-rollover", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(180_000)), CycleEndMS: new(int64(580_000)), DurationSeconds: new(int64(400)), UsedPercent: new(float64(2))},
			{ProviderWindowID: "w-future", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all", BoundaryAccuracy: "exact", CycleStartMS: new(int64(180_000)), CycleEndMS: new(int64(580_000)), DurationSeconds: new(int64(400)), UsedPercent: new(float64(3))},
		}, nil)

	// Unbounded call (maxObservedMS == nil) delegates to ListWindowStates.
	unbounded, err := st.QuotaSnapshots.ListWindowStatesAsOf(ctx, account, "codex", nil, nil)
	if err != nil {
		t.Fatalf("ListWindowStatesAsOf(nil): %v", err)
	}
	latest, err := st.QuotaSnapshots.ListWindowStates(ctx, account, "codex")
	if err != nil {
		t.Fatalf("ListWindowStates: %v", err)
	}
	if len(unbounded) != len(latest) {
		t.Fatalf("unbounded len=%d, want latest len=%d", len(unbounded), len(latest))
	}

	asOf, err := st.QuotaSnapshots.ListWindowStatesAsOf(ctx, account, "codex", nil, new(cutoff))
	if err != nil {
		t.Fatalf("ListWindowStatesAsOf(200k): %v", err)
	}
	byID := make(map[string]model.AccountQuotaWindowState, len(asOf))
	for _, state := range asOf {
		byID[state.ProviderWindowID] = state
	}
	if _, exists := byID["w-future"]; exists {
		t.Fatalf("post-cutoff window w-future must be excluded at cutoff %d: %#v", cutoff, byID["w-future"])
	}

	react := byID["w-reactivated"]
	if react.Generation != 1 || react.Availability != "inactive" || react.DeactivatedAtMS == nil || *react.DeactivatedAtMS != 160_000 || react.CurrentCycle != nil || react.PreviousCycle != nil || react.LastSeenAtMS != 100_000 {
		t.Fatalf("w-reactivated as of 200k = %#v, want gen=1 inactive deactivatedAt=160000 lastSeen=100000 nil cycles", react)
	}
	// ListEligibleClosedCyclesByWindow with ValidUntilMS=200k must pick generation 1 (not empty gen 2).
	closedGen1, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{{
		WindowID:                react.ID,
		CanonicalCurrentStartMS: 220_000,
		ValidUntilMS:            new(cutoff),
	}})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow gen1: %v", err)
	}
	if c, ok := closedGen1[react.ID]; !ok || c.ActualStartMS != 90_000 || c.ActualEndMS == nil || *c.ActualEndMS != 160_000 {
		t.Fatalf("expected gen1 closed cycle [90000, 160000), got %#v", closedGen1)
	}

	roll := byID["w-rollover"]
	if roll.Availability != "active" || roll.DeactivatedAtMS != nil || roll.LastSeenAtMS != 180_000 ||
		roll.CurrentCycle == nil || roll.CurrentCycle.State != "active" || roll.CurrentCycle.ActualStartMS != 50_000 ||
		roll.CurrentCycle.ActualEndMS != nil || roll.CurrentCycle.EndReason != "" || roll.PreviousCycle != nil {
		t.Fatalf("w-rollover as of 200k = %#v, want only the projected cycle starting 50000", roll)
	}
	// Exactly at the confirmation timestamp, both the activation and rollover
	// become visible and the confirmed removal takes its backdated effect.
	confirmed, err := st.QuotaSnapshots.ListWindowStatesAsOf(ctx, account, "codex", nil, new(int64(250_000)))
	if err != nil {
		t.Fatalf("ListWindowStatesAsOf(250k): %v", err)
	}
	confirmedByID := make(map[string]model.AccountQuotaWindowState, len(confirmed))
	for _, state := range confirmed {
		confirmedByID[state.ProviderWindowID] = state
	}
	if state := confirmedByID["w-reactivated"]; state.Availability != "active" || state.Generation != 2 || state.CurrentCycle == nil || state.CurrentCycle.ActualStartMS != 180_000 {
		t.Fatalf("reactivation not visible at 250k: %+v, cycle=%+v", state, state.CurrentCycle)
	}
	if state := confirmedByID["w-rollover"]; state.CurrentCycle == nil || state.CurrentCycle.ActualStartMS != 180_000 ||
		state.PreviousCycle == nil || state.PreviousCycle.ActualStartMS != 50_000 || state.PreviousCycle.ActualEndMS == nil || *state.PreviousCycle.ActualEndMS != 170_000 {
		t.Fatalf("rollover not visible at 250k: %+v, current=%+v, previous=%+v", state, state.CurrentCycle, state.PreviousCycle)
	}
	if state := confirmedByID["w-in-era-pending"]; state.Availability != "inactive" || state.DeactivatedAtMS == nil || *state.DeactivatedAtMS != 180_000 {
		t.Fatalf("confirmed backdated removal not visible at 250k: %+v", state)
	}

	postDeact := byID["w-post-deact"]
	if postDeact.Availability != "active" || postDeact.DeactivatedAtMS != nil || postDeact.LastSeenAtMS != 180_000 ||
		postDeact.CurrentCycle == nil || postDeact.CurrentCycle.State != "active" || postDeact.CurrentCycle.ActualStartMS != 90_000 || postDeact.CurrentCycle.ActualEndMS != nil {
		t.Fatalf("w-post-deact as of 200k = %#v, want active with projected cycle starting 90000", postDeact)
	}

	postPending := byID["w-post-pending"]
	if postPending.Availability != "active" || postPending.MissingSinceMS != nil || postPending.CurrentCycle == nil || postPending.CurrentCycle.State != "active" {
		t.Fatalf("w-post-pending as of 200k = %#v, want active with nil MissingSinceMS", postPending)
	}

	inEraPending := byID["w-in-era-pending"]
	if inEraPending.Availability != "pending_absent" || inEraPending.MissingSinceMS == nil || *inEraPending.MissingSinceMS != 180_000 ||
		inEraPending.DeactivatedAtMS != nil || inEraPending.CurrentCycle == nil || inEraPending.CurrentCycle.State != "active" ||
		inEraPending.CurrentCycle.ActualEndMS != nil || inEraPending.CurrentCycle.EndReason != "" || inEraPending.PreviousCycle != nil {
		t.Fatalf("w-in-era-pending as of 200k = %#v, want pending_absent at 180000 with projected active cycle", inEraPending)
	}
	for _, window := range []model.AccountQuotaWindowState{roll, inEraPending} {
		for _, at := range []int64{cutoff, 250_000} {
			got, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{{
				WindowID: window.ID, CanonicalCurrentStartMS: 300_000, ValidUntilMS: &at,
			}})
			if err != nil {
				t.Fatalf("closed cycle for %s at %d: %v", window.ProviderWindowID, at, err)
			}
			cycle, ok := got[window.ID]
			if ok != (at == 250_000) || (ok && cycle.ID != window.CurrentCycle.ID) {
				t.Fatalf("closed cycle for %s at %d = %+v, found=%t; want cycle %d only at 250k", window.ProviderWindowID, at, cycle, ok, window.CurrentCycle.ID)
			}
		}
	}

	prevBarrier := byID["w-prev-barrier"]
	if prevBarrier.CurrentCycle == nil || prevBarrier.CurrentCycle.ActualStartMS != 120_000 || prevBarrier.PreviousCycle != nil {
		t.Fatalf("w-prev-barrier as of 200k = %#v, want current cycle 120000 and nil PreviousCycle due to mode_changed barrier", prevBarrier)
	}

	closedInEra := byID["w-closed-in-era"]
	if closedInEra.CurrentCycle != nil || closedInEra.PreviousCycle == nil || closedInEra.PreviousCycle.ActualStartMS != 50_000 {
		t.Fatalf("w-closed-in-era as of 200k = %#v, want nil CurrentCycle and PreviousCycle starting 50000", closedInEra)
	}
}

func TestListEligibleClosedCyclesByWindowOverlapFence(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.RunDerivedStartupMaintenance(ctx); err != nil {
		t.Fatalf("run derived startup maintenance: %v", err)
	}

	const (
		account = "account-overlap"
		base    = int64(1_000_000)
		hour    = int64(3_600_000)
	)
	insertRepoQuotaObservation(t, st, account, "codex", "ov-1", "codex:rate-limits", "partial", base+10_000, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			BoundaryAccuracy: "exact", CycleStartMS: new(base), CycleEndMS: new(base + hour),
			DurationSeconds: new(int64(3600)), UsedPercent: new(float64(15)),
		}}, nil)
	insertRepoQuotaObservation(t, st, account, "codex", "ov-2", "codex:rate-limits", "partial", base+hour+10_000, true,
		[]model.AccountQuotaSnapshot{{
			ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed", ModelScopeKind: "all",
			BoundaryAccuracy: "exact", CycleStartMS: new(base + hour), CycleEndMS: new(base + 5*hour),
			DurationSeconds: new(int64(4 * 3600)), UsedPercent: new(float64(45)),
		}}, nil)
	insertRepoQuotaObservation(t, st, account, "codex", "ov-3", "codex:rate-limits", "delta", base+5*hour, true,
		nil, []model.AccountQuotaWindowRemoval{{
			ProviderWindowID: "weekly", ModelScopeKind: "all",
			ScopeFingerprint: quotasnapshot.ScopeFingerprint("all", "", nil),
		}})

	states, err := st.QuotaSnapshots.ListWindowStates(ctx, account, "codex")
	if err != nil || len(states) != 1 {
		t.Fatalf("list overlap states: %#v err=%v", states, err)
	}
	winID := states[0].ID

	// Cycle 2 [base+1h, base+5h) overlaps canonical start at base+3h (> +jitter) and must be
	// excluded in SQL BEFORE LIMIT 1 so cycle 1 [base, base+1h) is returned.
	got, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{{
		WindowID:                winID,
		CanonicalCurrentStartMS: base + 3*hour,
	}})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow overlap: %v", err)
	}
	if c, ok := got[winID]; !ok || c.ActualStartMS != base || c.ActualEndMS == nil || *c.ActualEndMS != base+hour {
		t.Fatalf("got %#v, want eligible older cycle [%d, %d)", got, base, base+hour)
	}

	// Exact jitter boundary: allowed at end-jitter, rejected at end-jitter-1.
	allowedAtBoundary, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{{
		WindowID:                winID,
		CanonicalCurrentStartMS: base + 5*hour - quotasnapshot.PreviousCycleOverlapJitterMS,
	}})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow at jitter boundary: %v", err)
	}
	if c, ok := allowedAtBoundary[winID]; !ok || c.ActualStartMS != base+hour {
		t.Fatalf("expected cycle 2 allowed at exact jitter boundary, got %#v", allowedAtBoundary)
	}
	rejectedPastBoundary, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{{
		WindowID:                winID,
		CanonicalCurrentStartMS: base + 5*hour - quotasnapshot.PreviousCycleOverlapJitterMS - 1,
	}})
	if err != nil {
		t.Fatalf("ListEligibleClosedCyclesByWindow past jitter boundary: %v", err)
	}
	if c, ok := rejectedPastBoundary[winID]; !ok || c.ActualStartMS != base {
		t.Fatalf("expected cycle 2 rejected 1ms past jitter boundary and fall through to cycle 1, got %#v", rejectedPastBoundary)
	}

	// Give the newest closed cycle an anchored-zero provenance marker. The
	// equivalent unmarked key must exclude it before picking the older row.
	const key = "same-provider-cycle"
	for _, storedKey := range []string{
		key + ":anchored-zero",
		key + ":observation:42",
		key + ":observation:42:anchored-zero",
	} {
		if _, err := st.SQLDB().Exec(`update account_quota_cycles set provider_cycle_key = ? where actual_start_ms = ?`,
			storedKey, base+hour); err != nil {
			t.Fatalf("set key %q: %v", storedKey, err)
		}
		for _, excludeKey := range []string{key, key + ":anchored-zero", key + ":observation:99"} {
			if !quotasnapshot.SameProviderCycleKey(storedKey, excludeKey) {
				t.Fatalf("SameProviderCycleKey(%q, %q) = false, want true", storedKey, excludeKey)
			}
			got, err := st.QuotaSnapshots.ListEligibleClosedCyclesByWindow(ctx, []quotasnapshot.EligibleClosedCycleQuery{{
				WindowID: winID, CanonicalCurrentStartMS: base + 5*hour, ExcludeProviderCycleKey: excludeKey,
			}})
			if c, ok := got[winID]; err != nil || !ok || c.ActualStartMS != base {
				t.Fatalf("stored=%q exclude=%q: got %#v err=%v want the older closed cycle", storedKey, excludeKey, got, err)
			}
		}
	}
	if quotasnapshot.SameProviderCycleKey(key+":reset:100", key) {
		t.Fatalf("SameProviderCycleKey must distinguish reset fragments")
	}
}
