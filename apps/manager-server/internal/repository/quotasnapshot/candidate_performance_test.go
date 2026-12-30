package quotasnapshot_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	quotasnapshot "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotasnapshot"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	quotasnapshotsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
	"modernc.org/sqlite"
)

const candidateObservationProbeName = "quota_candidate_lifecycle_probe"

var (
	candidateProbeOnce  sync.Once
	candidateProbeErr   error
	candidateProbeReads atomic.Int64
)

func registerCandidateObservationProbe(t *testing.T) {
	t.Helper()
	candidateProbeOnce.Do(func() {
		candidateProbeErr = sqlite.RegisterScalarFunction(candidateObservationProbeName, 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			candidateProbeReads.Add(1)
			return args[0], nil
		})
	})
	if candidateProbeErr != nil {
		t.Fatalf("register lifecycle read probe: %v", candidateProbeErr)
	}
}

func explainCandidateQueryPlan(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), "explain query plan "+query, args...)
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan explain query plan: %v", err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain query plan: %v", err)
	}
	return lines
}

func TestListCandidatesQueryPlanUsesCandidateIndex(t *testing.T) {
	_, db := seedCandidateHistory(t, 32)

	minMS := int64(5)
	maxMS := int64(25)
	cases := []struct {
		name  string
		minMS *int64
		maxMS *int64
	}{
		{name: "unbounded"},
		{name: "bounded", minMS: &minMS, maxMS: &maxMS},
	}
	verify := func(t *testing.T, phase string) {
		for _, tc := range cases {
			t.Run(phase+"/"+tc.name, func(t *testing.T) {
				query, args := quotasnapshot.BuildIndexedCandidatesQueryForTest("account-history", "codex", tc.minMS, tc.maxMS, 2000)
				lines := explainCandidateQueryPlan(t, db, query, args...)
				joined := strings.Join(lines, "\n")
				if got := strings.Count(joined, quotasnapshot.CandidateIndexName); got < 5 {
					t.Fatalf("expected all 5 seeks on %s (got %d):\n%s", quotasnapshot.CandidateIndexName, got, joined)
				}
				if !strings.Contains(joined, "USING INDEX "+quotasnapshot.CandidateIndexName+" (account_key=? AND provider=? AND <expr>=? AND source=? AND <expr>=?") {
					t.Fatalf("expected full partition-key seek on %s:\n%s", quotasnapshot.CandidateIndexName, joined)
				}
				if !strings.Contains(joined, "SEARCH s USING INTEGER PRIMARY KEY (rowid=?)") {
					t.Fatalf("expected outer payload hydration via primary key lookup:\n%s", joined)
				}
				if tc.minMS != nil && !strings.Contains(joined, "observed_at_ms>? AND observed_at_ms<?") {
					t.Fatalf("expected a direct observation-time range seek:\n%s", joined)
				}
				for _, line := range lines {
					upper := strings.ToUpper(line)
					for _, forbidden := range []string{"SCAN ACCOUNT_QUOTA_SNAPSHOTS", "SCAN S", "SCAN CANDIDATE", "SCAN HEAD", "BLOOM FILTER"} {
						if strings.Contains(upper, forbidden) {
							t.Fatalf("unexpected table scan (%s) in indexed plan:\n%s", forbidden, joined)
						}
					}
				}
			})
		}
	}
	verify(t, "before_analyze")
	if _, err := db.Exec(`analyze`); err != nil {
		t.Fatalf("analyze: %v", err)
	}
	verify(t, "after_analyze")
}

func TestListCandidatesBoundsHistoricalObservationReads(t *testing.T) {
	registerCandidateObservationProbe(t)
	st, db := seedCandidateHistory(t, 256)
	if _, err := db.Exec(`alter table account_quota_observations rename to candidate_test_observations`); err != nil {
		t.Fatalf("rename observations: %v", err)
	}
	if _, err := db.Exec(`create view account_quota_observations as
		select id, ` + candidateObservationProbeName + `(lifecycle_applied) as lifecycle_applied
		from candidate_test_observations`); err != nil {
		t.Fatalf("create observation read probe: %v", err)
	}

	if _, err := db.Exec(`drop index ` + quotasnapshot.CandidateIndexName); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	candidateProbeReads.Store(0)
	fallback, err := st.QuotaSnapshots.ListCandidates(ctx, "account-history", "codex", 2000)
	if err != nil || len(fallback) != 32 || candidateProbeReads.Load() < 1000 {
		t.Fatalf("fallback: %d candidates, %d observation reads, err=%v", len(fallback), candidateProbeReads.Load(), err)
	}
	candidateProbeReads.Store(0)
	if _, err := db.Exec(quotasnapshot.CandidateIndexSQL); err != nil {
		t.Fatal(err)
	}
	items, err := st.QuotaSnapshots.ListCandidates(ctx, "account-history", "codex", 2000)
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	const candidateCount = 2 * 2 * 8 // 2 windows * 2 sources * 8 per source
	if len(items) != candidateCount {
		t.Fatalf("candidates = %d, want %d", len(items), candidateCount)
	}
	if got := candidateProbeReads.Load(); got < candidateCount || got > candidateCount*2 {
		t.Fatalf("historical observation reads = %d, want between %d and %d", got, candidateCount, candidateCount*2)
	}
	for _, item := range items {
		if item.ObservedAtMS < 249 {
			t.Fatalf("returned old evidence: window=%s source=%s observed=%d", item.ProviderWindowID, item.Source, item.ObservedAtMS)
		}
	}

	// Bounded query deep in history must also stay bounded without scanning newer rows.
	candidateProbeReads.Store(0)
	minMS, maxMS := int64(20), int64(40)
	bounded, err := st.QuotaSnapshots.ListCandidatesBounded(context.Background(), "account-history", "codex", &minMS, &maxMS, 2000)
	if err != nil {
		t.Fatalf("list bounded candidates: %v", err)
	}
	if len(bounded) != candidateCount {
		t.Fatalf("bounded candidates = %d, want %d", len(bounded), candidateCount)
	}
	if got := candidateProbeReads.Load(); got < candidateCount || got > candidateCount*2 {
		t.Fatalf("bounded historical observation reads = %d, want between %d and %d", got, candidateCount, candidateCount*2)
	}
	for _, item := range bounded {
		if item.ObservedAtMS < 33 || item.ObservedAtMS > 40 {
			t.Fatalf("unexpected bounded evidence: window=%s source=%s observed=%d", item.ProviderWindowID, item.Source, item.ObservedAtMS)
		}
	}
}

func TestListCandidatesRanksBeforeReadingPayload(t *testing.T) {
	for _, withIndex := range []bool{false, true} {
		name := "fallback"
		if withIndex {
			name = "indexed"
		}
		t.Run(name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			db := st.SQLDB()
			db.SetMaxOpenConns(1)
			if withIndex {
				if err := st.RunDerivedStartupMaintenance(context.Background()); err != nil {
					t.Fatalf("prepare indexes: %v", err)
				}
			}
			for i := range 10 {
				seedLegacySnapshot(t, db, "account", "codex", "weekly", "weekly", "api_query", fmt.Sprint(i), 1000)
			}
			// A virtual payload makes loading either discarded row fail. All timestamps
			// tie, so the eight highest IDs must win in descending order.
			if _, err := db.Exec(`alter table account_quota_snapshots rename column description to original_description`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`create temp view account_quota_snapshots as
				select s.*, case when source_observation_id in ('0', '1')
					then json_extract('invalid', '$') else 'payload-' || source_observation_id end as description
				from main.account_quota_snapshots s`); err != nil {
				t.Fatal(err)
			}
			rows, err := quotasnapshot.New(db).ListCandidates(context.Background(), "account", "codex", 100)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 8 {
				t.Fatalf("got %d candidates, want 8", len(rows))
			}
			for i, row := range rows {
				if want := fmt.Sprintf("payload-%d", 9-i); row.Description != want {
					t.Fatalf("candidate %d description = %q, want %q", i, row.Description, want)
				}
			}
		})
	}
}

func TestListCandidatesIndexedAndFallbackAgreeOnAllContracts(t *testing.T) {
	ctx := context.Background()
	st, db := seedCandidateHistory(t, 20)

	// 1. Quiet api_query buried behind response_header rows plus non-empty window_label & description.
	if _, err := db.Exec(`update account_quota_snapshots set window_label = 'Label-' || id, description = 'Desc-' || id`); err != nil {
		t.Fatalf("set label/description: %v", err)
	}
	// 2. Legacy rows with 9 distinct model_ids_json scopes.
	for i := range 9 {
		seedLegacySnapshot(t, db, "account-history", "codex", "legacy-models", "model_quota", "custom_legacy_source", fmt.Sprintf("legacy-%d", i), int64(20+i))
		if _, err := db.Exec(`update account_quota_snapshots set
			model_scope_kind = 'models', model_scope_key = 'shared', model_ids_json = ?,
			window_label = ?, description = ?
			where id = (select max(id) from account_quota_snapshots)`,
			fmt.Sprintf(`["model-%d"]`, i), fmt.Sprintf("legacy-label-%d", i), fmt.Sprintf("legacy-desc-%d", i)); err != nil {
			t.Fatalf("set legacy model identity: %v", err)
		}
	}
	// 3. Availability states, timestamp ties, lifecycle_applied=0, null logical_window_id.
	for _, statement := range []string{
		`update account_quota_windows set availability = case provider_window_id
			when 'window-0' then 'pending_absent' else 'inactive' end`,
		`update account_quota_snapshots set observed_at_ms = 16 where observed_at_ms = 15`,
		`update account_quota_observations set lifecycle_applied = 0 where id = (select max(id) from account_quota_observations)`,
		`update account_quota_snapshots set logical_window_id = null where observation_id = (select max(id) - 1 from account_quota_observations)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("prepare lifecycle edge cases: %v", err)
		}
	}
	// 4. Legacy :codex-account: workspace key must be excluded.
	seedLegacySnapshot(t, db, "orphan:codex-account:workspace", "codex", "legacy-orphan", "five_hour", "inspection", "orphan", 30)

	// 5. Claude 4 evidence buckets (scope=all, five-hour) + models scope (bucket 0).
	const claudeNow = int64(1794538800000)
	claudeStart, claudeEnd, claudeDur := claudeNow-1000, claudeNow-1000+18000000, int64(18000)
	claudeWrites := make([]model.AccountQuotaObservationWrite, 0, 30)
	addClaude := func(idx int, windowID, scopeKind, scopeKey string, hasEnd, hasUsed bool) {
		id := fmt.Sprintf("claude-%s-%s-%d", windowID, scopeKind, idx)
		snap := model.AccountQuotaSnapshot{
			AccountKey: "claude-acc", Provider: "claude", ProviderWindowID: windowID,
			WindowKind: "five_hour", WindowMode: "unknown", ModelScopeKind: scopeKind, ModelScopeKey: scopeKey,
			ScopeFingerprint:  quotasnapshot.ScopeFingerprint(scopeKind, scopeKey, nil),
			InventoryScopeKey: "claude:quota-windows", ContentHash: id,
			Source: "response_header", SourceObservationID: id,
			ObservedAtMS: claudeNow + int64(idx), CreatedAtMS: claudeNow + int64(idx),
			BoundaryAccuracy: "unknown", DurationSeconds: &claudeDur,
			WindowLabel: "claude-lbl-" + id, Description: "claude-desc-" + id,
		}
		if hasEnd {
			snap.WindowMode, snap.BoundaryAccuracy, snap.CycleStartMS, snap.CycleEndMS = "fixed", "derived", &claudeStart, &claudeEnd
		}
		if hasUsed {
			u := float64(idx)
			snap.UsedPercent = &u
		}
		claudeWrites = append(claudeWrites, model.AccountQuotaObservationWrite{
			Observation: model.AccountQuotaObservation{
				AccountKey: snap.AccountKey, Provider: snap.Provider, Source: snap.Source,
				SourceObservationID: id, ObservationHash: id, InventoryMode: "partial",
				InventoryScopeKey: snap.InventoryScopeKey, ObservedAtMS: snap.ObservedAtMS,
				CreatedAtMS: snap.ObservedAtMS, WindowCount: 1,
			},
			Snapshots: []model.AccountQuotaSnapshot{snap},
		})
	}
	addClaude(0, "five-hour", "all", "", false, false) // bucket 0
	addClaude(1, "five-hour", "all", "", true, false)  // bucket 2
	addClaude(2, "five-hour", "all", "", true, true)   // bucket 3
	for i := 3; i < 16; i++ {
		addClaude(i, "five-hour", "all", "", false, true) // bucket 1 (13 rows)
	}
	for i := range 10 {
		addClaude(20+i, "five-hour", "models", "sonnet", i == 0, true) // non-all scope -> bucket 0
	}
	if err := st.QuotaSnapshots.InsertObservationWrites(ctx, claudeWrites); err != nil {
		t.Fatalf("insert claude writes: %v", err)
	}

	// 6. Codex detached stale predecessor headers: >8 consecutive stale headers + 59999/60000/60001ms boundary.
	const codexBase = int64(1795000000000)
	codexDur := int64(18000)
	activeStart := codexBase
	activeEnd := activeStart + codexDur*1000
	used10 := 10.0
	if err := st.QuotaSnapshots.InsertObservationWrites(ctx, []model.AccountQuotaObservationWrite{{
		Observation: model.AccountQuotaObservation{
			AccountKey: "codex-stale", Provider: "codex", Source: "api_query",
			SourceObservationID: "codex-active-1", ObservationHash: "codex-active-1",
			InventoryMode: "complete", InventoryScopeKey: "codex:rate-limits",
			ObservedAtMS: activeStart + 1000, CreatedAtMS: activeStart + 1000, WindowCount: 1,
		},
		Snapshots: []model.AccountQuotaSnapshot{{
			AccountKey: "codex-stale", Provider: "codex", ProviderWindowID: "five-hour",
			WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all",
			ScopeFingerprint:  quotasnapshot.ScopeFingerprint("all", "", nil),
			InventoryScopeKey: "codex:rate-limits", ContentHash: "codex-active-1",
			Source: "api_query", SourceObservationID: "codex-active-1",
			ObservedAtMS: activeStart + 1000, CreatedAtMS: activeStart + 1000,
			BoundaryAccuracy: "exact", CycleStartMS: &activeStart, CycleEndMS: &activeEnd,
			DurationSeconds: &codexDur, UsedPercent: &used10,
		}},
	}}); err != nil {
		t.Fatalf("seed codex-stale active window: %v", err)
	}
	var windowID, activationID int64
	if err := db.QueryRow(`select w.id, a.id from account_quota_windows w
		join account_quota_window_activations a on a.window_id = w.id
		where w.account_key = 'codex-stale' and w.provider = 'codex'`).Scan(&windowID, &activationID); err != nil {
		t.Fatalf("lookup codex-stale window: %v", err)
	}
	insertDetachedHeader := func(idx int, observedAt, endMS, dur int64) {
		obsIDRaw := fmt.Sprintf("codex-detached-%d", idx)
		res, err := db.Exec(`insert into account_quota_observations (
			observation_hash, account_key, provider, source, source_observation_id,
			inventory_scope_key, inventory_mode, observed_at_ms, window_count, lifecycle_applied, created_at_ms
		) values (?, 'codex-stale', 'codex', 'response_header', ?, 'codex:rate-limits', 'partial', ?, 1, 1, ?)`,
			obsIDRaw, obsIDRaw, observedAt, observedAt)
		if err != nil {
			t.Fatalf("insert detached obs %d: %v", idx, err)
		}
		obsID, _ := res.LastInsertId()
		if _, err := db.Exec(`insert into account_quota_snapshots (
			observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, scope_fingerprint,
			content_hash, source, source_observation_id, observed_at_ms, boundary_accuracy,
			cycle_start_ms, cycle_end_ms, duration_seconds, used_percent, created_at_ms
		) values (?, ?, ?, null, 'codex-stale', 'codex', 'five-hour', 'five_hour', 'fixed', 'all', ?,
			?, 'response_header', ?, ?, 'derived', ?, ?, ?, 99, ?)`,
			obsID, windowID, activationID, quotasnapshot.ScopeFingerprint("all", "", nil),
			obsIDRaw, obsIDRaw, observedAt, endMS-dur*1000, endMS, dur, observedAt); err != nil {
			t.Fatalf("insert detached snapshot %d: %v", idx, err)
		}
	}
	// Exact boundaries around activeEnd - 60000:
	// - activeEnd - 60001 -> EXCLUDED (stale)
	// - activeEnd - 60000 -> KEPT (not strictly less than -60000)
	// - activeEnd - 59999 -> KEPT
	// Plus 10 consecutive stale detached headers newer than them.
	insertDetachedHeader(1, activeStart+2000, activeEnd-60001, codexDur)
	insertDetachedHeader(2, activeStart+2001, activeEnd-60000, codexDur)
	insertDetachedHeader(3, activeStart+2002, activeEnd-59999, codexDur)
	insertDetachedHeader(4, activeStart+2003, activeEnd-120000, codexDur+3600) // different duration -> KEPT
	for i := range 10 {
		insertDetachedHeader(10+i, activeStart+3000+int64(i), activeEnd-120000, codexDur) // stale -> EXCLUDED
	}

	ptr := func(v int64) *int64 { return &v }
	type queryCase struct {
		account, provider string
		minMS, maxMS      *int64
		limit             int
	}
	queries := []queryCase{
		{account: "account-history", provider: "codex", limit: 1},
		{account: "account-history", provider: "codex", limit: 9},
		{account: "account-history", provider: "codex", limit: 2000},
		{account: " account-history ", provider: " codex ", limit: 0},
		{account: "account-history", provider: "codex", minMS: ptr(5), maxMS: nil, limit: 2000},
		{account: "account-history", provider: "codex", minMS: nil, maxMS: ptr(10), limit: 2000},
		{account: "account-history", provider: "codex", minMS: ptr(5), maxMS: ptr(10), limit: 2000},
		{account: "account-history", provider: "codex", minMS: ptr(10), maxMS: ptr(10), limit: 2000},
		{account: "account-history", provider: "codex", minMS: ptr(12), maxMS: ptr(10), limit: 2000},
		{account: "orphan:codex-account:workspace", provider: "codex", limit: 2000},
		{account: "claude-acc", provider: "claude", limit: 2000},
		{account: "claude-acc", provider: "claude", minMS: ptr(claudeNow), maxMS: ptr(claudeNow + 5), limit: 2000},
		{account: "codex-stale", provider: "codex", limit: 2000},
		{account: "account-history", provider: "xai", limit: 2000},
		{account: "missing-account", provider: "codex", limit: 2000},
	}

	indexedRepo := quotasnapshot.New(db)
	indexedResults := make([][]model.AccountQuotaSnapshot, len(queries))
	for i, q := range queries {
		items, err := indexedRepo.ListCandidatesBounded(ctx, q.account, q.provider, q.minMS, q.maxMS, q.limit)
		if err != nil {
			t.Fatalf("indexed query %+v: %v", q, err)
		}
		indexedResults[i] = items
	}

	// Spot-check critical invariants on codex-stale and claude-acc results.
	codexStaleItems := indexedResults[12]
	seenDetached := map[string]bool{}
	for _, item := range codexStaleItems {
		seenDetached[item.SourceObservationID] = true
	}
	if seenDetached["codex-detached-1"] || seenDetached["codex-detached-10"] {
		t.Fatalf("stale detached codex headers were not excluded: %+v", seenDetached)
	}
	if !seenDetached["codex-detached-2"] || !seenDetached["codex-detached-3"] || !seenDetached["codex-detached-4"] || !seenDetached["codex-active-1"] {
		t.Fatalf("expected non-stale codex headers and api_query to remain visible: %+v", seenDetached)
	}
	claudeItems := indexedResults[10]
	seenClaude := map[string]bool{}
	for _, item := range claudeItems {
		seenClaude[item.SourceObservationID] = true
	}
	for _, want := range []string{"claude-five-hour-all-0", "claude-five-hour-all-1", "claude-five-hour-all-2", "claude-five-hour-all-15"} {
		if !seenClaude[want] {
			t.Fatalf("missing claude evidence bucket item %s in %+v", want, seenClaude)
		}
	}

	// Drop candidate index and compare fresh fallback repo output byte-for-byte.
	if _, err := db.Exec(`drop index ` + quotasnapshot.CandidateIndexName); err != nil {
		t.Fatalf("drop candidate index: %v", err)
	}
	fallbackRepo := quotasnapshot.New(db)
	for i, q := range queries {
		items, err := fallbackRepo.ListCandidatesBounded(ctx, q.account, q.provider, q.minMS, q.maxMS, q.limit)
		if err != nil {
			t.Fatalf("fallback query %+v: %v", q, err)
		}
		if !reflect.DeepEqual(items, indexedResults[i]) {
			t.Fatalf("indexed and fallback candidates differ for %+v:\nindexed=%+v\nfallback=%+v", q, indexedResults[i], items)
		}
	}
}

func TestListCandidatesSwitchesToIndexedAfterOnlinePreparation(t *testing.T) {
	ctx := context.Background()
	registerCandidateObservationProbe(t)
	_, db := seedCandidateHistory(t, 64)
	if _, err := db.Exec(`drop index ` + quotasnapshot.CandidateIndexName); err != nil {
		t.Fatalf("drop candidate index: %v", err)
	}
	// Populated table defers candidate index creation on startup.
	if err := sqliterepo.RunDerivedStartupMaintenance(ctx, db); err != nil {
		t.Fatalf("run startup maintenance: %v", err)
	}
	if _, err := db.Exec(`alter table account_quota_observations rename to candidate_online_observations`); err != nil {
		t.Fatalf("rename observations: %v", err)
	}
	if _, err := db.Exec(`create view account_quota_observations as
		select id, ` + candidateObservationProbeName + `(lifecycle_applied) as lifecycle_applied
		from candidate_online_observations`); err != nil {
		t.Fatalf("create observation read probe: %v", err)
	}

	repo := quotasnapshot.New(db)
	candidateProbeReads.Store(0)
	before, err := repo.ListCandidates(ctx, "account-history", "codex", 2000)
	if err != nil || len(before) != 32 {
		t.Fatalf("fallback ListCandidates = (%d, %v), want (32, nil)", len(before), err)
	}
	if got := candidateProbeReads.Load(); got < 256 {
		t.Fatalf("expected fallback scan to probe full history (>=256), got %d", got)
	}

	// Online single-index preparation creates the index; the SAME repository
	// instance must switch to the bounded indexed path without restarting.
	if err := sqliterepo.PrepareSingleDerivedIndex(ctx, db, quotasnapshot.CandidateIndexName); err != nil {
		t.Fatalf("prepare single derived index: %v", err)
	}
	candidateProbeReads.Store(0)
	after, err := repo.ListCandidates(ctx, "account-history", "codex", 2000)
	if err != nil {
		t.Fatalf("indexed ListCandidates after online prepare: %v", err)
	}
	if got := candidateProbeReads.Load(); got < 32 || got > 64 {
		t.Fatalf("expected SAME repo to switch to bounded indexed reads (32..64) after online prepare, got %d", got)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("results changed after online index activation:\nbefore=%+v\nafter=%+v", before, after)
	}
}

func seedCandidateHistory(t testing.TB, history int) (*store.Store, *sql.DB) {
	t.Helper()
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db)
	if err := st.RunDerivedStartupMaintenance(context.Background()); err != nil {
		t.Fatalf("prepare candidate indexes: %v", err)
	}
	writes := make([]model.AccountQuotaObservationWrite, 0, 4)
	for window := range 2 {
		for _, source := range []string{"response_header", "inspection"} {
			identity := fmt.Sprintf("initial-%d-%s", window, source)
			writes = append(writes, model.AccountQuotaObservationWrite{
				Observation: model.AccountQuotaObservation{
					ObservationHash: identity, AccountKey: "account-history", Provider: "codex",
					Source: source, SourceObservationID: identity, InventoryScopeKey: "codex:rate-limits",
					InventoryMode: "partial", ObservedAtMS: 1, WindowCount: 1, CreatedAtMS: 1,
				},
				Snapshots: []model.AccountQuotaSnapshot{{
					AccountKey: "account-history", Provider: "codex", ProviderWindowID: fmt.Sprintf("window-%d", window),
					WindowKind: "model_quota", WindowMode: "unknown", ModelScopeKind: "all",
					ScopeFingerprint: quotasnapshot.ScopeFingerprint("all", "", nil), ContentHash: identity,
					InventoryScopeKey: "codex:rate-limits", Source: source, SourceObservationID: identity,
					ObservedAtMS: 1, BoundaryAccuracy: "unknown", CreatedAtMS: 1,
				}},
			})
		}
	}
	if err := st.QuotaSnapshots.InsertObservationWrites(context.Background(), writes); err != nil {
		t.Fatalf("seed candidate history: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin history seed: %v", err)
	}
	defer tx.Rollback()
	observation, err := tx.Prepare(`insert into account_quota_observations (
		observation_hash, account_key, provider, source, source_observation_id,
		inventory_scope_key, inventory_mode, observed_at_ms, window_count, lifecycle_applied, created_at_ms
	) select ?, account_key, provider, source, ?, inventory_scope_key, inventory_mode, ?, 1, 1, ?
	from account_quota_observations where id = ?`)
	if err != nil {
		t.Fatalf("prepare history observations: %v", err)
	}
	defer observation.Close()
	snapshot, err := tx.Prepare(`insert into account_quota_snapshots (
		observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
		provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
		model_ids_json, scope_fingerprint, content_hash, source, source_observation_id,
		observed_at_ms, boundary_accuracy, created_at_ms
	) select ?, logical_window_id, activation_id, cycle_id, account_key, provider,
		provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
		model_ids_json, scope_fingerprint, content_hash, source, ?, ?, boundary_accuracy, ?
	from account_quota_snapshots where id = ?`)
	if err != nil {
		t.Fatalf("prepare history snapshots: %v", err)
	}
	defer snapshot.Close()
	for timestamp := 2; timestamp <= history; timestamp++ {
		for baseID := 1; baseID <= 4; baseID++ {
			identity := fmt.Sprintf("history-%d-%d", timestamp, baseID)
			result, err := observation.Exec(identity, identity, timestamp, timestamp, baseID)
			if err != nil {
				t.Fatalf("seed history observation: %v", err)
			}
			id, err := result.LastInsertId()
			if err != nil {
				t.Fatalf("read history observation ID: %v", err)
			}
			if _, err := snapshot.Exec(id, identity, timestamp, timestamp, baseID); err != nil {
				t.Fatalf("seed history snapshot: %v", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit history seed: %v", err)
	}
	return st, db
}

// seedCodexScaleFixture builds either a single-cycle fixture (matching #1592:
// 1 api_query + N-1 response_header in one active cycle) or a multi-cycle
// fixture (spread across 100 closed/active cycles, simulating long-lived accounts).
func seedCodexScaleFixture(b *testing.B, totalRows int, multiCycle bool) (*sql.DB, string) {
	b.Helper()
	dbPath := filepath.Join(b.TempDir(), "scale.sqlite")
	db, err := sqliterepo.Open(dbPath)
	if err != nil {
		b.Fatalf("open sqlite: %v", err)
	}
	b.Cleanup(func() { _ = db.Close() })
	st := store.New(db)
	if err := st.RunDerivedStartupMaintenance(context.Background()); err != nil {
		b.Fatalf("startup maintenance: %v", err)
	}

	const (
		provider = "codex"
		durSec   = int64(18000)
		durMS    = durSec * 1000
		baseMS   = int64(1790000000000)
	)
	accountKey, ok := usageidentity.AccountKey(usageidentity.Fields{AuthProviderSnapshot: provider, AuthIndex: "codex-bench"})
	if !ok {
		b.Fatal("missing fixture account key")
	}
	used0 := 1.0
	start0 := baseMS
	end0 := start0 + durMS
	durSecVal := durSec
	if err := st.QuotaSnapshots.InsertObservationWrites(context.Background(), []model.AccountQuotaObservationWrite{{
		Observation: model.AccountQuotaObservation{
			AccountKey: accountKey, Provider: provider, Source: "api_query",
			SourceObservationID: "api-0", ObservationHash: "api-0",
			InventoryMode: "complete", InventoryScopeKey: "codex:rate-limits",
			ObservedAtMS: start0 + 1, CreatedAtMS: start0 + 1, WindowCount: 1,
		},
		Snapshots: []model.AccountQuotaSnapshot{{
			AccountKey: accountKey, Provider: provider, ProviderWindowID: "five-hour",
			WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all",
			ScopeFingerprint:  quotasnapshot.ScopeFingerprint("all", "", nil),
			InventoryScopeKey: "codex:rate-limits", ContentHash: "api-0",
			Source: "api_query", SourceObservationID: "api-0",
			ObservedAtMS: start0 + 1, CreatedAtMS: start0 + 1,
			BoundaryAccuracy: "exact", CycleStartMS: &start0, CycleEndMS: &end0,
			DurationSeconds: &durSecVal, UsedPercent: &used0,
		}},
	}}); err != nil {
		b.Fatalf("seed initial api_query: %v", err)
	}
	var windowID, activationID, activeCycleID int64
	if err := db.QueryRow(`select w.id, a.id, c.id from account_quota_windows w
		join account_quota_window_activations a on a.window_id = w.id
		join account_quota_cycles c on c.activation_id = a.id
		where w.account_key = ? and w.provider = ?`, accountKey, provider).Scan(&windowID, &activationID, &activeCycleID); err != nil {
		b.Fatalf("lookup seed lifecycle ids: %v", err)
	}

	tx, err := db.Begin()
	if err != nil {
		b.Fatalf("begin bulk seed: %v", err)
	}
	defer tx.Rollback()

	cycleIDs := []int64{activeCycleID}
	if multiCycle {
		// Create 99 older closed cycles so the active cycle stays realistic (~1% of rows).
		const totalCycles = 100
		cycleIDs = make([]int64, totalCycles)
		for ci := range totalCycles - 1 {
			cStart := baseMS - int64(totalCycles-1-ci)*durMS
			cEnd := cStart + durMS
			res, err := tx.Exec(`insert into account_quota_cycles (
				activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
				actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
				created_at_ms, updated_at_ms
			) values (?, ?, 'closed', ?, ?, ?, ?, ?, 'exact', 'scheduled', ?, ?)`,
				activationID, fmt.Sprintf("fixed:%d:%d", durSec, cEnd), cStart, cEnd, cStart, cEnd, durSec, cStart, cEnd)
			if err != nil {
				b.Fatalf("seed closed cycle %d: %v", ci, err)
			}
			cid, _ := res.LastInsertId()
			cycleIDs[ci] = cid
		}
		cycleIDs[totalCycles-1] = activeCycleID
	}

	obsStmt, err := tx.Prepare(`insert into account_quota_observations (
		observation_hash, account_key, provider, source, source_observation_id,
		inventory_scope_key, inventory_mode, observed_at_ms, window_count, lifecycle_applied, created_at_ms
	) values (?, ?, ?, 'response_header', ?, 'codex:rate-limits', 'partial', ?, 1, 1, ?)`)
	if err != nil {
		b.Fatalf("prepare obs: %v", err)
	}
	defer obsStmt.Close()
	snapStmt, err := tx.Prepare(`insert into account_quota_snapshots (
		observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
		provider_window_id, window_kind, window_mode, model_scope_kind, scope_fingerprint,
		content_hash, source, source_observation_id, observed_at_ms, boundary_accuracy,
		cycle_start_ms, cycle_end_ms, duration_seconds, used_percent, created_at_ms
	) values (?, ?, ?, ?, ?, ?, 'five-hour', 'five_hour', 'fixed', 'all', ?, ?, 'response_header', ?, ?, 'derived', ?, ?, ?, ?, ?)`)
	if err != nil {
		b.Fatalf("prepare snap: %v", err)
	}
	defer snapStmt.Close()

	fp := quotasnapshot.ScopeFingerprint("all", "", nil)
	headerRows := totalRows - 1
	for i := range headerRows {
		cycleIdx := 0
		if multiCycle {
			cycleIdx = (i * len(cycleIDs)) / headerRows
		}
		cid := cycleIDs[cycleIdx]
		cStart := baseMS
		if multiCycle {
			cStart = baseMS - int64(len(cycleIDs)-1-cycleIdx)*durMS
		}
		cEnd := cStart + durMS
		obsAt := cStart + int64(i%10000) + 10
		if multiCycle && cycleIdx == len(cycleIDs)-1 {
			obsAt = baseMS + int64(i%10000) + 10
		} else if !multiCycle {
			obsAt = baseMS + int64(i) + 10
		}
		tag := fmt.Sprintf("hdr-%d", i)
		res, err := obsStmt.Exec(tag, accountKey, provider, tag, obsAt, obsAt)
		if err != nil {
			b.Fatalf("insert obs %d: %v", i, err)
		}
		obsID, _ := res.LastInsertId()
		used := float64(i%95) + 1
		if _, err := snapStmt.Exec(obsID, windowID, activationID, cid, accountKey, provider, fp, tag, tag, obsAt, cStart, cEnd, durSec, used, obsAt); err != nil {
			b.Fatalf("insert snap %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit bulk seed: %v", err)
	}
	return db, accountKey
}

func BenchmarkListCandidatesScale(b *testing.B) {
	ctx := context.Background()
	for _, dist := range []struct {
		name       string
		multiCycle bool
	}{
		{name: "single_cycle", multiCycle: false},
		{name: "multi_cycle", multiCycle: true},
	} {
		for _, n := range []int{1000, 32768, 271229} {
			b.Run(fmt.Sprintf("%s_%d", dist.name, n), func(b *testing.B) {
				db, accountKey := seedCodexScaleFixture(b, n, dist.multiCycle)
				if _, err := db.Exec(`analyze`); err != nil {
					b.Fatal(err)
				}

				b.Run("ListCandidates_indexed", func(b *testing.B) {
					repo := quotasnapshot.New(db)
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						items, err := repo.ListCandidates(ctx, accountKey, "codex", 2000)
						if err != nil || len(items) != 9 {
							b.Fatalf("indexed ListCandidates = (%d, %v), want 9", len(items), err)
						}
					}
				})

				b.Run("ListWindowStates", func(b *testing.B) {
					repo := quotasnapshot.New(db)
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						states, err := repo.ListWindowStates(ctx, accountKey, "codex")
						if err != nil || len(states) != 1 {
							b.Fatalf("ListWindowStates = (%d, %v), want 1", len(states), err)
						}
					}
				})

				serviceQuery := func(b *testing.B) {
					// A fresh store after dropping the index must not reuse the
					// previously cached successful index probe.
					svc := quotasnapshotsvc.New(store.New(db))
					req := quotasnapshotsvc.QueryRequest{
						NowMS: 1790000000000 + int64(n) + 1000,
						Accounts: []quotasnapshotsvc.QueryAccount{{
							RowKey:   "row-1",
							Provider: "codex",
							Account:  quotasnapshotsvc.AccountTarget{AuthIndex: "codex-bench"},
						}},
					}
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						resp, err := svc.Query(ctx, req)
						if err != nil || len(resp.Items) != 1 || len(resp.Items[0].Windows) != 1 {
							b.Fatalf("Service.Query = (%+v, %v)", resp, err)
						}
					}
				}
				b.Run("ServiceQuery_indexed", serviceQuery)
				b.Run("SnapshotInsert_indexed", func(b *testing.B) { benchmarkCandidateInsert(b, db) })

				// Measure index size delta and fallback timing.
				before := candidateFreePages(b, db)
				if _, err := db.Exec(`drop index ` + quotasnapshot.CandidateIndexName); err != nil {
					b.Fatalf("drop candidate index: %v", err)
				}
				indexBytes := candidateFreePages(b, db) - before
				b.Run("index_size", func(b *testing.B) {
					b.ReportMetric(float64(indexBytes), "index-B")
					b.ReportMetric(0, "ns/op")
				})

				b.Run("ServiceQuery_fallback_id_only", serviceQuery)
				b.Run("SnapshotInsert_without_index", func(b *testing.B) { benchmarkCandidateInsert(b, db) })
				b.Run("ListCandidates_fallback_id_only", func(b *testing.B) {
					repo := quotasnapshot.New(db)
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						items, err := repo.ListCandidates(ctx, accountKey, "codex", 2000)
						if err != nil || len(items) != 9 {
							b.Fatalf("fallback ListCandidates = (%d, %v), want 9", len(items), err)
						}
					}
				})
			})
		}
	}
}

// Measure SQLite snapshot insertion only, not the rest of the collector path.
// Roll back each 512-row batch to compare writes against identical history.
func benchmarkCandidateInsert(b *testing.B, db *sql.DB) {
	b.ReportMetric(512, "rows/op")
	for range b.N {
		b.StopTimer()
		tx, err := db.Begin()
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		result, err := tx.Exec(`insert into account_quota_snapshots (
			observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, scope_fingerprint,
			content_hash, source, source_observation_id, observed_at_ms, boundary_accuracy,
			cycle_start_ms, cycle_end_ms, duration_seconds, used_percent, created_at_ms
		) select observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, scope_fingerprint,
			content_hash, source, 'new-' || source_observation_id, observed_at_ms + 1000000, boundary_accuracy,
			cycle_start_ms, cycle_end_ms, duration_seconds, used_percent, created_at_ms + 1000000
		from account_quota_snapshots order by id desc limit 512`)
		b.StopTimer()
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			b.Fatal(rollbackErr)
		}
		if err != nil {
			b.Fatal(err)
		}
		if n, err := result.RowsAffected(); n != 512 || err != nil {
			b.Fatalf("inserted %d of 512 snapshots: %v", n, err)
		}
	}
}

// Free pages include WAL changes and isolate the pages released by dropping
// only the candidate index, without rebuilding the comparison database.
func candidateFreePages(b *testing.B, db *sql.DB) int64 {
	b.Helper()
	var pages, size int64
	if err := db.QueryRow(`pragma freelist_count`).Scan(&pages); err != nil {
		b.Fatal(err)
	}
	if err := db.QueryRow(`pragma page_size`).Scan(&size); err != nil {
		b.Fatal(err)
	}
	return pages * size
}
