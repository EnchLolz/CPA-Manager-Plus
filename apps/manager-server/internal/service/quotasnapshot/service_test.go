package quotasnapshot

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/codexquota"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	quotasnapshotrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func newQuotaSnapshotTestService(t *testing.T, nowMS int64) *Service {
	service, _ := newQuotaSnapshotTestServiceWithPath(t, nowMS)
	return service
}

func newQuotaSnapshotTestServiceWithPath(t *testing.T, nowMS int64) (*Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	service := New(st)
	service.now = func() time.Time { return time.UnixMilli(nowMS) }
	return service, path
}

func quotaSnapshotTestAccount() AccountTarget {
	return AccountTarget{
		AuthFileSnapshot:     "codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "auth-1",
		AccountSnapshot:      "user@example.com",
	}
}

func writeQuotaLifecycleSnapshotForKey(
	t *testing.T,
	service *Service,
	accountKey, observationID string,
	observedAtMS, cycleStartMS, cycleEndMS, durationSeconds int64,
	usedPercent float64,
	planType string,
) {
	t.Helper()
	entry := WriteEntry{
		Provider: "codex",
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: observationID,
			ObservedAtMS:        observedAtMS,
			InventoryScopeKey:   "codex:rate-limits",
			InventoryMode:       "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID:    "weekly",
			WindowKind:          "weekly",
			WindowMode:          "fixed",
			ModelScopeKind:      "family",
			ModelScopeKey:       "codex_main",
			Source:              "api_query",
			SourceObservationID: observationID,
			ObservedAtMS:        observedAtMS,
			BoundaryAccuracy:    "exact",
			CycleStartMS:        &cycleStartMS,
			CycleEndMS:          &cycleEndMS,
			DurationSeconds:     &durationSeconds,
			UsedPercent:         &usedPercent,
			PlanType:            planType,
		}},
	}
	observation, err := normalizeObservationInput(accountKey, "codex", entry, service.now().UnixMilli())
	if err != nil {
		t.Fatalf("normalize quota observation: %v", err)
	}
	snapshot, err := normalizeWindowInput(accountKey, "codex", entry.Windows[0], service.now().UnixMilli())
	if err != nil {
		t.Fatalf("normalize quota snapshot: %v", err)
	}
	snapshot.InventoryScopeKey = observation.InventoryScopeKey
	write := model.AccountQuotaObservationWrite{
		Observation: observation,
		Snapshots:   []model.AccountQuotaSnapshot{snapshot},
	}
	write.Observation.WindowCount = len(write.Snapshots)
	write.Snapshots[0].ContentHash = snapshotContentHash(write.Snapshots[0])
	write.Observation.ObservationHash = observationHash(write)
	if err := service.store.QuotaSnapshots.InsertObservationWrites(context.Background(), []model.AccountQuotaObservationWrite{write}); err != nil {
		t.Fatalf("write quota lifecycle snapshot: %v", err)
	}
}

func TestWriteQuerySelectsLatestCompleteObservationAndMergesCodexResetCredits(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(10_000)
	cycleEnd := int64(30_000)
	duration := int64(20)
	apiUsed := 20.0
	headerUsed := 35.0
	available := int64(2)

	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 15_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &apiUsed, ResetCreditsAvailable: &available,
			ResetCredits: []ResetCredit{{ID: "credit-1", ExpiresAtMS: 100_000}},
		}},
	}}})
	if err != nil {
		t.Fatalf("write api snapshot: %v", err)
	}
	_, err = service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "response_header",
			ObservedAtMS: 19_000, BoundaryAccuracy: "derived",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &headerUsed,
		}},
	}}})
	if err != nil {
		t.Fatalf("write header snapshot: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query snapshots: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
		t.Fatalf("query result = %#v", result)
	}
	window := result.Items[0].Windows[0]
	if window.Source != "response_header" || window.UsedPercent == nil || *window.UsedPercent != headerUsed {
		t.Fatalf("selected window = %#v", window)
	}
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != available || len(window.ResetCredits) != 1 {
		t.Fatalf("reset credits were not merged: %#v", window)
	}
	if got := window.FieldSources["reset_credits"].Source; got != "api_query" {
		t.Fatalf("reset credit source = %q, want api_query", got)
	}
}

func TestCodexQuotaSnapshotsStayMemberScopedAndIgnoreLegacyWorkspaceKey(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, 50_000)
	ctx := context.Background()
	cycleStart := int64(100)
	cycleEnd := int64(18_100)
	duration := int64(18)
	window := func(used float64, observedAtMS int64) WindowInput {
		return WindowInput{
			ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "all", Source: "api_query", SourceObservationID: fmt.Sprintf("observation-%d", observedAtMS),
			ObservedAtMS: observedAtMS, BoundaryAccuracy: "exact", UsedPercent: &used,
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
		}
	}
	account := func(member string) AccountTarget {
		return AccountTarget{
			AuthFileSnapshot:      member + ".json",
			AuthProviderSnapshot:  "codex",
			AuthAccountIDSnapshot: "workspace-1",
			AuthIndex:             "auth-" + member,
			AccountSnapshot:       member + "@example.com",
			Source:                member + ".json",
		}
	}
	for _, entry := range []WriteEntry{
		{RowKey: "alice", Provider: "codex", Account: account("alice"), Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "observation-1000", ObservedAtMS: 1_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		}, Windows: []WindowInput{window(10, 1_000)}},
		{RowKey: "bob", Provider: "codex", Account: account("bob"), Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "observation-2000", ObservedAtMS: 2_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		}, Windows: []WindowInput{window(20, 2_000)}},
	} {
		if _, err := service.Write(ctx, WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
			t.Fatalf("write %s snapshot: %v", entry.RowKey, err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open quota database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// This is the v3 workspace-only key emitted before Codex member identity
	// was introduced. It is intentionally left orphaned rather than fanned out.
	legacyWorkspaceKey := "usage-account-history:3:codex-account:636F646578:776F726B73706163652D31"
	if _, err := db.Exec(`insert into account_quota_snapshots (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, source, source_observation_id, observed_at_ms,
		boundary_accuracy, used_percent, created_at_ms
	) values (?, 'codex', 'five-hour', 'five_hour', 'fixed', 'all',
		'api_query', 'legacy-workspace', 3_000, 'exact', 99, 3_000)`, legacyWorkspaceKey); err != nil {
		t.Fatalf("insert legacy workspace snapshot: %v", err)
	}

	alice := account("alice")
	bob := account("bob")
	aliceKey, aliceOK := usageidentity.AccountKey(alice.identityFields("codex"))
	bobKey, bobOK := usageidentity.AccountKey(bob.identityFields("codex"))
	if !aliceOK || !bobOK || aliceKey == bobKey {
		t.Fatalf("member account keys = alice:%q/%v bob:%q/%v", aliceKey, aliceOK, bobKey, bobOK)
	}
	for _, test := range []struct {
		name    string
		rowKey  string
		account AccountTarget
		want    float64
	}{
		{name: "Alice", rowKey: "alice", account: alice, want: 10},
		{name: "Bob", rowKey: "bob", account: bob, want: 20},
	} {
		result, err := service.Query(ctx, QueryRequest{Accounts: []QueryAccount{{
			RowKey: test.rowKey, Provider: "codex", Account: test.account,
		}}})
		if err != nil {
			t.Fatalf("query %s snapshot: %v", test.name, err)
		}
		if len(result.Items) != 1 || result.Items[0].AccountKey == legacyWorkspaceKey || len(result.Items[0].Windows) != 1 {
			t.Fatalf("%s query included legacy/fan-out data: %#v", test.name, result)
		}
		if result.Items[0].Windows[0].UsedPercent == nil || *result.Items[0].Windows[0].UsedPercent != test.want {
			t.Fatalf("%s used percent = %#v, want %v", test.name, result.Items[0].Windows[0], test.want)
		}
	}
	var aliceRows, bobRows, legacyRows int
	if err := db.QueryRow(`select count(*) from account_quota_snapshots where account_key = ?`, aliceKey).Scan(&aliceRows); err != nil {
		t.Fatalf("count Alice snapshots: %v", err)
	}
	if err := db.QueryRow(`select count(*) from account_quota_snapshots where account_key = ?`, bobKey).Scan(&bobRows); err != nil {
		t.Fatalf("count Bob snapshots: %v", err)
	}
	if err := db.QueryRow(`select count(*) from account_quota_snapshots where account_key = ?`, legacyWorkspaceKey).Scan(&legacyRows); err != nil {
		t.Fatalf("count legacy snapshots: %v", err)
	}
	if aliceRows != 1 || bobRows != 1 || legacyRows != 1 {
		t.Fatalf("quota snapshot rows were migrated/fanned out: Alice=%d Bob=%d legacy=%d", aliceRows, bobRows, legacyRows)
	}
}

func TestQueryBridgesLegacyCodexPreviousCycleOnlyForConsistentPersonalPlan(t *testing.T) {
	for _, test := range []struct {
		name              string
		previousPlan      string
		legacyCurrentPlan string
		memberCurrentPlan string
		mixedMemberPlan   string
		memberStartOffset int64
		wantBridge        bool
	}{
		{name: "Plus", previousPlan: "plus", legacyCurrentPlan: "plus", memberCurrentPlan: "plus", wantBridge: true},
		{name: "Free", previousPlan: "free", legacyCurrentPlan: "free", memberCurrentPlan: "free", wantBridge: true},
		{name: "Pro", previousPlan: "pro", legacyCurrentPlan: "pro", memberCurrentPlan: "pro", wantBridge: true},
		{name: "Go", previousPlan: "go", legacyCurrentPlan: "go", memberCurrentPlan: "go", wantBridge: true},
		{name: "normalized personal plan", previousPlan: " Plus ", legacyCurrentPlan: "PLUS", memberCurrentPlan: "plus", wantBridge: true},
		{name: "Team", previousPlan: "team", legacyCurrentPlan: "team", memberCurrentPlan: "team"},
		{name: "Business", previousPlan: "business", legacyCurrentPlan: "business", memberCurrentPlan: "business"},
		{name: "Enterprise", previousPlan: "enterprise", legacyCurrentPlan: "enterprise", memberCurrentPlan: "enterprise"},
		{name: "Edu", previousPlan: "edu", legacyCurrentPlan: "edu", memberCurrentPlan: "edu"},
		{name: "unknown plan", previousPlan: "", legacyCurrentPlan: "", memberCurrentPlan: ""},
		{name: "future plan", previousPlan: "starter", legacyCurrentPlan: "starter", memberCurrentPlan: "starter"},
		{name: "plan changed", previousPlan: "free", legacyCurrentPlan: "plus", memberCurrentPlan: "plus"},
		{name: "mixed member cycle", previousPlan: "plus", legacyCurrentPlan: "plus", memberCurrentPlan: "plus", mixedMemberPlan: "team"},
		{name: "current boundary mismatch", previousPlan: "plus", legacyCurrentPlan: "plus", memberCurrentPlan: "plus", memberStartOffset: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, path := newQuotaSnapshotTestServiceWithPath(t, 250_000)
			account := AccountTarget{
				AuthFileSnapshot:      "member.json",
				AuthProviderSnapshot:  "codex",
				AuthAccountIDSnapshot: "workspace-1",
				AuthIndex:             "auth-member",
				AccountSnapshot:       "member@example.com",
				Source:                "member.json",
			}
			memberKey, memberOK := usageidentity.AccountKey(account.identityFields("codex"))
			legacyKey, legacyOK := usageidentity.LegacyCodexWorkspaceAccountKey("codex", "workspace-1")
			if !memberOK || !legacyOK || memberKey == legacyKey {
				t.Fatalf("quota bridge keys = member:%q/%v legacy:%q/%v", memberKey, memberOK, legacyKey, legacyOK)
			}

			const durationSeconds = int64(100)
			const previousStartMS = int64(100_000)
			const currentStartMS = int64(200_000)
			const currentEndMS = int64(300_000)
			writeQuotaLifecycleSnapshotForKey(t, service, legacyKey, "legacy-previous", 150_000,
				previousStartMS, currentStartMS, durationSeconds, 70, test.previousPlan)
			writeQuotaLifecycleSnapshotForKey(t, service, legacyKey, "legacy-current", 220_000,
				currentStartMS, currentEndMS, durationSeconds, 90, test.legacyCurrentPlan)
			memberStartMS := currentStartMS + test.memberStartOffset
			memberEndMS := currentEndMS + test.memberStartOffset
			writeQuotaLifecycleSnapshotForKey(t, service, memberKey, "member-current", 221_000,
				memberStartMS, memberEndMS, durationSeconds, 11, test.memberCurrentPlan)
			if test.mixedMemberPlan != "" {
				writeQuotaLifecycleSnapshotForKey(t, service, memberKey, "member-current-mixed", 222_000,
					memberStartMS, memberEndMS, durationSeconds, 12, test.mixedMemberPlan)
			}

			result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
				RowKey: "member", Provider: "codex", Account: account,
			}}, NowMS: 250_000})
			if err != nil {
				t.Fatalf("query bridged quota lifecycle: %v", err)
			}
			if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
				t.Fatalf("quota bridge result = %#v", result)
			}
			window := result.Items[0].Windows[0]
			wantUsedPercent := 11.0
			if test.mixedMemberPlan != "" {
				wantUsedPercent = 12
			}
			if window.UsedPercent == nil || *window.UsedPercent != wantUsedPercent {
				t.Fatalf("member current usage was replaced by legacy workspace data: %#v", window)
			}
			if gotBridge := window.PreviousCycle != nil; gotBridge != test.wantBridge {
				t.Fatalf("previous cycle bridged = %v, want %v: %#v", gotBridge, test.wantBridge, window.PreviousCycle)
			}
			if test.wantBridge {
				if c := window.AccountingCycle; c == nil || c.PreviousStartMS == nil || c.PreviousEndMS == nil ||
					*c.PreviousStartMS != previousStartMS || *c.PreviousEndMS != currentStartMS {
					t.Fatalf("missing vetted period in accounting: %+v", c)
				}
				if window.CurrentCycle == nil || window.PreviousCycle.ActualStartMS != previousStartMS ||
					window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != currentStartMS ||
					window.PreviousCycle.EndReason != "scheduled" ||
					window.PreviousCycle.ActivationID == window.CurrentCycle.ActivationID {
					t.Fatalf("bridged previous cycle = %#v current=%#v", window.PreviousCycle, window.CurrentCycle)
				}
			}

			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatalf("open quota bridge database: %v", err)
			}
			defer db.Close()
			var legacySnapshots, memberSnapshots int
			if err := db.QueryRow(`select count(*) from account_quota_snapshots where account_key = ?`, legacyKey).Scan(&legacySnapshots); err != nil {
				t.Fatalf("count legacy quota snapshots: %v", err)
			}
			if err := db.QueryRow(`select count(*) from account_quota_snapshots where account_key = ?`, memberKey).Scan(&memberSnapshots); err != nil {
				t.Fatalf("count member quota snapshots: %v", err)
			}
			wantMemberSnapshots := 1
			if test.mixedMemberPlan != "" {
				wantMemberSnapshots = 2
			}
			if legacySnapshots != 2 || memberSnapshots != wantMemberSnapshots {
				t.Fatalf("quota query rewrote snapshots: legacy=%d member=%d", legacySnapshots, memberSnapshots)
			}
		})
	}
}

func TestQueryKeepsMemberPreviousCycleInsteadOfLegacyWorkspaceCycle(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 250_000)
	account := AccountTarget{
		AuthFileSnapshot:      "member.json",
		AuthProviderSnapshot:  "codex",
		AuthAccountIDSnapshot: "workspace-1",
		AuthIndex:             "auth-member",
		AccountSnapshot:       "member@example.com",
		Source:                "member.json",
	}
	memberKey, _ := usageidentity.AccountKey(account.identityFields("codex"))
	legacyKey, _ := usageidentity.LegacyCodexWorkspaceAccountKey("codex", "workspace-1")
	for _, accountKey := range []string{legacyKey, memberKey} {
		writeQuotaLifecycleSnapshotForKey(t, service, accountKey, accountKey+"-previous", 150_000,
			100_000, 200_000, 100, 70, "plus")
		writeQuotaLifecycleSnapshotForKey(t, service, accountKey, accountKey+"-current", 220_000,
			200_000, 300_000, 100, 10, "plus")
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "member", Provider: "codex", Account: account,
	}}, NowMS: 250_000})
	if err != nil {
		t.Fatalf("query member lifecycle: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
		t.Fatalf("member lifecycle result = %#v", result)
	}
	window := result.Items[0].Windows[0]
	if window.CurrentCycle == nil || window.PreviousCycle == nil ||
		window.PreviousCycle.ActivationID != window.CurrentCycle.ActivationID {
		t.Fatalf("member previous cycle was replaced by legacy workspace cycle: current=%#v previous=%#v", window.CurrentCycle, window.PreviousCycle)
	}
}

func TestLegacyCodexQuotaBridgeAcceptsOnlyReliableClosedCycleReasons(t *testing.T) {
	currentStartMS := int64(200_000)
	currentEndMS := int64(300_000)
	previousEndMS := currentStartMS
	durationSeconds := int64(100)
	cycle := func(id, activationID int64, state, endReason string, startMS int64, endMS *int64) *model.AccountQuotaCycle {
		return &model.AccountQuotaCycle{
			ID:               id,
			ActivationID:     activationID,
			State:            state,
			ScheduledStartMS: &startMS,
			ScheduledEndMS:   endMS,
			ActualStartMS:    startMS,
			ActualEndMS:      endMS,
			DurationSeconds:  &durationSeconds,
			BoundaryAccuracy: "exact",
			EndReason:        endReason,
		}
	}
	for _, test := range []struct {
		endReason string
		want      bool
	}{
		{endReason: "scheduled", want: true},
		{endReason: "provider_reset", want: true},
		{endReason: "early_reset", want: true},
		{endReason: "mode_changed"},
		{endReason: "window_removed"},
		{endReason: ""},
	} {
		t.Run(test.endReason, func(t *testing.T) {
			current := model.AccountQuotaWindowState{
				WindowMode:   "fixed",
				Availability: "active",
				CurrentCycle: cycle(3, 2, "active", "", currentStartMS, nil),
			}
			legacy := model.AccountQuotaWindowState{
				WindowMode:    "fixed",
				Availability:  "active",
				CurrentCycle:  cycle(2, 1, "active", "", currentStartMS, nil),
				PreviousCycle: cycle(1, 1, "closed", test.endReason, 100_000, &previousEndMS),
			}
			current.CurrentCycle.ScheduledEndMS = &currentEndMS
			legacy.CurrentCycle.ScheduledEndMS = &currentEndMS
			if got := legacyCodexQuotaBridgeCyclesMatch(current, legacy); got != test.want {
				t.Fatalf("legacyCodexQuotaBridgeCyclesMatch(%q) = %v, want %v", test.endReason, got, test.want)
			}
		})
	}
}

func TestWriteQueryDoesNotMergeOlderResetCreditsAfterNewZeroCount(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(10_000)
	cycleEnd := int64(30_000)
	duration := int64(20)
	used := 20.0
	one := int64(1)
	zero := int64(0)

	for _, entry := range []WriteEntry{
		{
			Provider: "codex", Account: quotaSnapshotTestAccount(),
			Windows: []WindowInput{{
				ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
				WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
				ObservedAtMS: 15_000, BoundaryAccuracy: "exact",
				CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
				UsedPercent: &used, ResetCreditsAvailable: &one,
				ResetCredits: []ResetCredit{{ID: "credit-1", ExpiresAtMS: 100_000}},
			}},
		},
		{
			Provider: "codex", Account: quotaSnapshotTestAccount(),
			Windows: []WindowInput{{
				ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
				WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
				ObservedAtMS: 19_000, BoundaryAccuracy: "exact",
				CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
				UsedPercent: &used, ResetCreditsAvailable: &zero,
			}},
		},
	} {
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
			t.Fatalf("write reset credit observation: %v", err)
		}
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query reset credit snapshots: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != 0 || len(window.ResetCredits) != 0 {
		t.Fatalf("new zero count retained older reset credits: %#v", window)
	}
	if source := window.FieldSources["reset_credits_available"]; source.ObservedAtMS != 19_000 {
		t.Fatalf("zero count source = %#v", source)
	}
	if _, ok := window.FieldSources["reset_credits"]; ok {
		t.Fatalf("cleared reset credits retained stale field source: %#v", window.FieldSources)
	}
}

func TestResetCreditsExplicitEmptyOverridesOldRecords(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(1_000)
	cycleEnd := int64(19_001_000)
	duration := int64(19_000)
	two := int64(2)
	used := 20.0

	// T1: available=2, credits=[A, B] @ 10_000
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 10_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &two,
			ResetCredits: []ResetCredit{
				{ID: "credit-a", ExpiresAtMS: 100_000},
				{ID: "credit-b", ExpiresAtMS: 200_000},
			},
		}},
	}}})
	if err != nil {
		t.Fatalf("write T1: %v", err)
	}

	// T2: available=2, credits=[] (explicit empty) @ 20_000
	_, err = service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 20_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &two,
			ResetCredits: []ResetCredit{},
		}},
	}}})
	if err != nil {
		t.Fatalf("write T2: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
		NowMS: 20_000,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != 2 {
		t.Fatalf("available count = %v, want 2", window.ResetCreditsAvailable)
	}
	if len(window.ResetCredits) != 0 {
		t.Fatalf("expected 0 reset credits, got %#v", window.ResetCredits)
	}
	source, ok := window.FieldSources["reset_credits"]
	if !ok {
		t.Fatalf("missing reset_credits field source: %#v", window.FieldSources)
	}
	if source.ObservedAtMS != 20_000 {
		t.Fatalf("reset_credits field source observedAtMS = %d, want 20_000", source.ObservedAtMS)
	}
}

func TestResetCreditsOmittedFieldAllowsFallback(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(1_000)
	cycleEnd := int64(19_001_000)
	duration := int64(19_000)
	two := int64(2)
	used := 20.0

	// T1: credits=[A, B] @ 10_000
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 10_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &two,
			ResetCredits: []ResetCredit{
				{ID: "credit-a", ExpiresAtMS: 100_000},
				{ID: "credit-b", ExpiresAtMS: 200_000},
			},
		}},
	}}})
	if err != nil {
		t.Fatalf("write T1: %v", err)
	}

	// T2: only count=2 updated, reset_credits omitted (nil) @ 20_000
	_, err = service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 20_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &two,
		}},
	}}})
	if err != nil {
		t.Fatalf("write T2: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
		NowMS: 20_000,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != 2 {
		t.Fatalf("available count = %v, want 2", window.ResetCreditsAvailable)
	}
	if len(window.ResetCredits) != 2 {
		t.Fatalf("expected 2 fallback reset credits, got %#v", window.ResetCredits)
	}
	source, ok := window.FieldSources["reset_credits"]
	if !ok {
		t.Fatalf("missing reset_credits field source: %#v", window.FieldSources)
	}
	if source.ObservedAtMS != 10_000 {
		t.Fatalf("fallback reset_credits field source observedAtMS = %d, want 10_000", source.ObservedAtMS)
	}
}

func TestResetCreditsNewerZeroCountBlocksOldDetails(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(1_000)
	cycleEnd := int64(19_001_000)
	duration := int64(19_000)
	two := int64(2)
	zero := int64(0)
	used := 20.0

	// T1: count=2, credits=[A, B] @ 10_000
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 10_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &two,
			ResetCredits: []ResetCredit{
				{ID: "credit-a", ExpiresAtMS: 100_000},
				{ID: "credit-b", ExpiresAtMS: 200_000},
			},
		}},
	}}})
	if err != nil {
		t.Fatalf("write T1: %v", err)
	}

	// T2: count=0, credits omitted (nil) @ 20_000
	_, err = service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 20_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &zero,
		}},
	}}})
	if err != nil {
		t.Fatalf("write T2: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
		NowMS: 20_000,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != 0 {
		t.Fatalf("available count = %v, want 0", window.ResetCreditsAvailable)
	}
	if countSource, ok := window.FieldSources["reset_credits_available"]; !ok || countSource.ObservedAtMS != 20_000 {
		t.Fatalf("expected reset_credits_available source @ 20_000, got %#v", window.FieldSources)
	}
	if len(window.ResetCredits) != 0 {
		t.Fatalf("expected 0 reset credits, got %#v", window.ResetCredits)
	}
	if _, ok := window.FieldSources["reset_credits"]; ok {
		t.Fatalf("expected no reset_credits field source, got %#v", window.FieldSources)
	}
}

func TestResetCreditsOlderZeroCountDoesNotClearNewerDetails(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(1_000)
	cycleEnd := int64(19_001_000)
	duration := int64(19_000)
	zero := int64(0)
	used := 20.0

	// T1: count=0, credits omitted @ 10_000
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 10_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &zero,
		}},
	}}})
	if err != nil {
		t.Fatalf("write T1: %v", err)
	}

	// T2: count omitted, credits=[A] @ 20_000
	_, err = service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 20_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used,
			ResetCredits: []ResetCredit{
				{ID: "credit-a", ExpiresAtMS: 100_000},
			},
		}},
	}}})
	if err != nil {
		t.Fatalf("write T2: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
		NowMS: 20_000,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != 0 {
		t.Fatalf("available count = %v, want 0", window.ResetCreditsAvailable)
	}
	countSource, ok := window.FieldSources["reset_credits_available"]
	if !ok || countSource.ObservedAtMS != 10_000 {
		t.Fatalf("expected reset_credits_available field source at 10_000, got %#v", window.FieldSources)
	}
	if len(window.ResetCredits) != 1 || window.ResetCredits[0].ID != "credit-a" {
		t.Fatalf("expected newer reset credits [credit-a] preserved, got %#v", window.ResetCredits)
	}
	creditsSource, ok := window.FieldSources["reset_credits"]
	if !ok || creditsSource.ObservedAtMS != 20_000 {
		t.Fatalf("expected reset_credits field source at 20_000, got %#v", window.FieldSources)
	}
}

func TestResetCreditsSameObservationZeroCountDominatesConflictingDetails(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(1_000)
	cycleEnd := int64(19_001_000)
	duration := int64(19_000)
	zero := int64(0)
	used := 20.0

	// Single observation @ 20_000: count=0 conflicting with credits=[A]
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 20_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &zero,
			ResetCredits: []ResetCredit{
				{ID: "credit-a", ExpiresAtMS: 100_000},
			},
		}},
	}}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
		NowMS: 20_000,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != 0 {
		t.Fatalf("available count = %v, want 0", window.ResetCreditsAvailable)
	}
	if window.ResetCredits == nil || len(window.ResetCredits) != 0 {
		t.Fatalf("expected explicit empty reset credits slice, got %#v", window.ResetCredits)
	}
	creditsSource, ok := window.FieldSources["reset_credits"]
	if !ok || creditsSource.ObservedAtMS != 20_000 {
		t.Fatalf("expected reset_credits field source at 20_000 to be preserved, got %#v", window.FieldSources)
	}
}

func TestResetCreditsExplicitEmptySurvivesPersistence(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	cycleStart := int64(1_000)
	cycleEnd := int64(19_001_000)
	duration := int64(19_000)
	two := int64(2)
	used := 20.0

	// Write explicit empty credits []
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:five_hour", WindowKind: "five_hour",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 15_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &two,
			ResetCredits: []ResetCredit{},
		}},
	}}})
	if err != nil {
		t.Fatalf("write explicit empty: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
		NowMS: 15_000,
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.ResetCredits == nil || len(window.ResetCredits) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", window.ResetCredits)
	}
	source, ok := window.FieldSources["reset_credits"]
	if !ok || source.ObservedAtMS != 15_000 {
		t.Fatalf("expected reset_credits field source at 15_000, got %#v", window.FieldSources)
	}

	// Verify JSON marshaling of Window retains "reset_credits":[]
	data, err := json.Marshal(window)
	if err != nil {
		t.Fatalf("marshal window: %v", err)
	}
	if !strings.Contains(string(data), `"reset_credits":[]`) {
		t.Fatalf("window json = %s, want explicit empty reset_credits array", string(data))
	}
}

func TestQueryPreservesCodexAPIFieldsBeyondRawCandidateLimit(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 5_000_000)
	cycleStart := int64(1_000_000)
	cycleEnd := int64(6_000_000)
	duration := int64(5_000)
	available := int64(1)
	apiUsed := 10.0
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
			ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 1_000,
			BoundaryAccuracy: "exact", CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd,
			DurationSeconds: &duration, UsedPercent: &apiUsed, ResetCreditsAvailable: &available,
		}},
	}}})
	if err != nil {
		t.Fatalf("write api snapshot: %v", err)
	}

	for batch := 0; batch < 6; batch++ {
		entries := make([]WriteEntry, 400)
		for index := range entries {
			used := 20.0 + float64(batch)
			entries[index] = WriteEntry{
				Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
					ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed",
					ModelScopeKind: "all", Source: "response_header",
					ObservedAtMS: 2_000 + int64(batch*400+index), BoundaryAccuracy: "derived",
					CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
					UsedPercent: &used,
				}},
			}
		}
		if _, err := service.Write(context.Background(), WriteRequest{Entries: entries}); err != nil {
			t.Fatalf("write header batch %d: %v", batch, err)
		}
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query snapshots: %v", err)
	}
	window := result.Items[0].Windows[0]
	if window.Source != "response_header" {
		t.Fatalf("latest source = %q, want response_header", window.Source)
	}
	if window.ResetCreditsAvailable == nil || *window.ResetCreditsAvailable != available {
		t.Fatalf("api reset credits were crowded out: %#v", window)
	}
	if got := window.FieldSources["reset_credits_available"].Source; got != "api_query" {
		t.Fatalf("reset credit source = %q, want api_query", got)
	}
}

func TestWriteRejectsWindowsOutsideObservationEnvelope(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	base := WindowInput{
		ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "unknown",
		ModelScopeKind: "all", Source: "api_query", SourceObservationID: "provider-query",
		ObservedAtMS: 10_000, BoundaryAccuracy: "unknown",
	}
	tests := []struct {
		name        string
		mutate      func(*WindowInput)
		wantMessage string
	}{
		{
			name: "source", mutate: func(window *WindowInput) { window.Source = "response_header" },
			wantMessage: "source must match observation source",
		},
		{
			name: "observation time", mutate: func(window *WindowInput) { window.ObservedAtMS++ },
			wantMessage: "observed_at_ms must match observation observed_at_ms",
		},
		{
			name: "source observation id", mutate: func(window *WindowInput) { window.SourceObservationID = "other-query" },
			wantMessage: "source_observation_id must match observation source_observation_id",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			window := base
			testCase.mutate(&window)
			_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
				Provider: "codex", Account: quotaSnapshotTestAccount(),
				Observation: &ObservationInput{
					Source: "api_query", SourceObservationID: "provider-query",
					ObservedAtMS: 10_000, InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
				},
				Windows: []WindowInput{window},
			}}})
			if err == nil || !strings.Contains(err.Error(), testCase.wantMessage) {
				t.Fatalf("write error = %v, want %q", err, testCase.wantMessage)
			}
		})
	}
}

func TestWriteRejectsInvalidQuotaBoundaries(t *testing.T) {
	tests := []struct {
		name        string
		window      func() WindowInput
		wantMessage string
	}{
		{
			name: "zero start",
			window: func() WindowInput {
				start, end, duration := int64(0), int64(11_000), int64(10)
				return WindowInput{ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000, BoundaryAccuracy: "exact", CycleStartMS: &start, CycleEndMS: &end, DurationSeconds: &duration}
			},
			wantMessage: "cycle_start_ms must be greater than 0",
		},
		{
			name: "zero end",
			window: func() WindowInput {
				start, end, duration := int64(1_000), int64(0), int64(1)
				return WindowInput{ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000, BoundaryAccuracy: "exact", CycleStartMS: &start, CycleEndMS: &end, DurationSeconds: &duration}
			},
			wantMessage: "cycle_end_ms must be greater than 0",
		},
		{
			name: "duration mismatch",
			window: func() WindowInput {
				start, end, duration := int64(1_000), int64(11_000), int64(9)
				return WindowInput{ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000, BoundaryAccuracy: "exact", CycleStartMS: &start, CycleEndMS: &end, DurationSeconds: &duration}
			},
			wantMessage: "cycle boundaries must match duration_seconds",
		},
		{
			name: "fractional derived duration",
			window: func() WindowInput {
				start, end := int64(1_000), int64(2_500)
				return WindowInput{ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000, BoundaryAccuracy: "unknown", CycleStartMS: &start, CycleEndMS: &end}
			},
			wantMessage: "cycle boundary difference must be a whole number of seconds",
		},
		{
			name: "nonpositive derived start",
			window: func() WindowInput {
				end, duration := int64(500), int64(1)
				return WindowInput{ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000, BoundaryAccuracy: "unknown", CycleEndMS: &end, DurationSeconds: &duration}
			},
			wantMessage: "derived cycle_start_ms must be greater than 0",
		},
		{
			name: "duration overflow",
			window: func() WindowInput {
				duration := int64(math.MaxInt64)
				return WindowInput{ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "rolling", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000, BoundaryAccuracy: "estimated", DurationSeconds: &duration}
			},
			wantMessage: "duration_seconds is too large",
		},
		{
			name: "derived end overflow",
			window: func() WindowInput {
				start, duration := int64(math.MaxInt64-500), int64(1)
				return WindowInput{ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "rolling", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000, BoundaryAccuracy: "estimated", CycleStartMS: &start, DurationSeconds: &duration}
			},
			wantMessage: "derived cycle_end_ms is too large",
		},
		{
			name: "rolling expiry overflow",
			window: func() WindowInput {
				duration := int64(1)
				return WindowInput{ProviderWindowID: "rolling", WindowKind: "rolling", WindowMode: "rolling", ModelScopeKind: "all", Source: "api_query", ObservedAtMS: math.MaxInt64 - 500, BoundaryAccuracy: "estimated", DurationSeconds: &duration}
			},
			wantMessage: "rolling window expiry is too large",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			nowMS := int64(20_000)
			observedAtMS := int64(10_000)
			if testCase.name == "rolling expiry overflow" {
				nowMS = math.MaxInt64 - 500
				observedAtMS = nowMS
			}
			service := newQuotaSnapshotTestService(t, nowMS)
			_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
				Provider: "codex", Account: quotaSnapshotTestAccount(),
				Observation: &ObservationInput{Source: "api_query", SourceObservationID: testCase.name, ObservedAtMS: observedAtMS, InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial"},
				Windows:     []WindowInput{testCase.window()},
			}}})
			if err == nil || !strings.Contains(err.Error(), testCase.wantMessage) {
				t.Fatalf("write error = %v, want %q", err, testCase.wantMessage)
			}
		})
	}
}

func TestWriteRejectsNegativeResetCreditsAvailable(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	available := int64(-1)
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
			ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "unknown",
			ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000,
			BoundaryAccuracy: "unknown", ResetCreditsAvailable: &available,
		}},
	}}})
	if err == nil || !strings.Contains(err.Error(), "reset_credits_available must be greater than or equal to 0") {
		t.Fatalf("write error = %v, want negative reset credit validation", err)
	}
}

func TestWriteRejectsOverlongObservationID(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	longID := strings.Repeat("x", maxObservationIDLen+1)
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: longID, ObservedAtMS: 10_000,
			InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "unknown",
			ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000,
			BoundaryAccuracy: "unknown",
		}},
	}}})
	if err == nil || !strings.Contains(err.Error(), "source_observation_id must be less than or equal to") {
		t.Fatalf("write error = %v, want observation id length validation", err)
	}
}

func TestWriteRejectsInvalidWindowRelationships(t *testing.T) {
	base := WindowInput{
		ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "unknown",
		ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000,
		BoundaryAccuracy: "unknown",
	}
	tests := []struct {
		name   string
		mutate func(*WindowInput)
		want   string
	}{
		{
			name: "container without relationship",
			mutate: func(window *WindowInput) {
				window.ContainerWindowID = "weekly"
			},
			want: "relationship_kind is required",
		},
		{
			name: "relationship without container",
			mutate: func(window *WindowInput) {
				window.RelationshipKind = "concurrent_subwindow"
			},
			want: "container_provider_window_id is required",
		},
		{
			name: "unsupported relationship",
			mutate: func(window *WindowInput) {
				window.RelationshipKind = "nested"
				window.ContainerWindowID = "weekly"
			},
			want: "unsupported relationship_kind",
		},
		{
			name: "self relationship",
			mutate: func(window *WindowInput) {
				window.RelationshipKind = "concurrent_subwindow"
				window.ContainerWindowID = "five-hour"
			},
			want: "must differ",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, 20_000)
			window := base
			testCase.mutate(&window)
			_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
				Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{window},
			}}})
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("write error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func TestNormalizeResetCreditsCanonicalizesOrderAndRejectsConflictingExpiry(t *testing.T) {
	first, err := normalizeResetCredits([]ResetCredit{
		{ID: "Credit-B", ExpiresAtMS: 20},
		{ID: " credit-a ", ExpiresAtMS: 10},
		{ID: "CREDIT-A", ExpiresAtMS: 10},
	})
	if err != nil {
		t.Fatalf("normalize reset credits: %v", err)
	}
	second, err := normalizeResetCredits([]ResetCredit{
		{ID: "CREDIT-A", ExpiresAtMS: 10},
		{ID: "Credit-B", ExpiresAtMS: 20},
	})
	if err != nil || fmt.Sprintf("%v", first) != fmt.Sprintf("%v", second) {
		t.Fatalf("canonical reset credits differ: first=%v second=%v err=%v", first, second, err)
	}
	if len(first) != 2 || first[0].ID != "CREDIT-A" || first[1].ID != "Credit-B" {
		t.Fatalf("canonical reset credits = %#v", first)
	}
	if _, err := normalizeResetCredits([]ResetCredit{
		{ID: "credit-a", ExpiresAtMS: 10},
		{ID: "CREDIT-A", ExpiresAtMS: 11},
	}); err == nil || !strings.Contains(err.Error(), "conflicting expiry") {
		t.Fatalf("conflicting reset credit error = %v", err)
	}
}

func TestWriteRejectsConflictingWindowMutations(t *testing.T) {
	base := quotaLifecycleFixedWindow("five-hour", "five_hour", 1_000, 5*60*60, 20)
	tests := []struct {
		name  string
		entry WriteEntry
		want  string
	}{
		{
			name: "duplicate reported window",
			entry: quotaLifecycleWriteEntryWithObservation(
				"partial", "inspection", "duplicate-reported", "codex:rate-limits", 2_000,
				[]WindowInput{base, base},
			),
			want: "duplicates",
		},
		{
			name: "removed window in complete inventory",
			entry: func() WriteEntry {
				entry := quotaLifecycleWriteEntryWithObservation(
					"complete", "inspection", "complete-removal", "codex:rate-limits", 2_000, nil,
				)
				entry.RemovedWindows = []RemovedWindowInput{{ProviderWindowID: "five-hour", ModelScopeKind: "all"}}
				return entry
			}(),
			want: "require delta inventory_mode",
		},
		{
			name: "duplicate removed window",
			entry: func() WriteEntry {
				entry := quotaLifecycleWriteEntryWithObservation(
					"delta", "inspection", "duplicate-removed", "codex:rate-limits", 2_000, nil,
				)
				entry.RemovedWindows = []RemovedWindowInput{
					{ProviderWindowID: "five-hour", ModelScopeKind: "all"},
					{ProviderWindowID: "five-hour", ModelScopeKind: "all"},
				}
				return entry
			}(),
			want: "duplicates",
		},
		{
			name: "reported and removed overlap",
			entry: func() WriteEntry {
				entry := quotaLifecycleWriteEntryWithObservation(
					"delta", "inspection", "overlap", "codex:rate-limits", 2_000, []WindowInput{base},
				)
				entry.RemovedWindows = []RemovedWindowInput{{ProviderWindowID: "five-hour", ModelScopeKind: "all"}}
				return entry
			}(),
			want: "conflicts",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, 20_000)
			_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{testCase.entry}})
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("write error = %v, want substring %q", err, testCase.want)
			}
		})
	}
}

func TestNormalizeRemovedWindowRequiresKindForCodexSecondaryAlias(t *testing.T) {
	if _, err := normalizeRemovedWindow("codex", RemovedWindowInput{
		ProviderWindowID: "secondary",
		ModelScopeKind:   "all",
	}); err == nil || !strings.Contains(err.Error(), "window_kind") {
		t.Fatalf("secondary removal without window kind error = %v", err)
	}

	removed, err := normalizeRemovedWindow("codex", RemovedWindowInput{
		ProviderWindowID: "secondary",
		WindowKind:       "monthly",
		ModelScopeKind:   "all",
	})
	if err != nil {
		t.Fatalf("monthly secondary removal: %v", err)
	}
	if removed.ProviderWindowID != "monthly" || removed.ScopeFingerprint == "" {
		t.Fatalf("monthly secondary removal = %#v", removed)
	}
}

func TestWriteRejectsTooManyWindowMutations(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: make([]WindowInput, maxWriteEntries+1),
	}}})
	if err == nil || !strings.Contains(err.Error(), "window mutations") {
		t.Fatalf("write error = %v, want mutation limit", err)
	}
}

func TestWriteKeepsCanonicalFieldOnlyObservationChangesIdempotent(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, 20_000)
	start, end, duration := int64(1_000), int64(11_000), int64(10)
	write := func(available int64) {
		_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
			Provider: "codex", Account: quotaSnapshotTestAccount(),
			Observation: &ObservationInput{Source: "api_query", SourceObservationID: "same-observation", ObservedAtMS: 10_000, InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial"},
			Windows: []WindowInput{{
				ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query", SourceObservationID: "same-observation", ObservedAtMS: 10_000, BoundaryAccuracy: "exact", CycleStartMS: &start, CycleEndMS: &end, DurationSeconds: &duration, ResetCreditsAvailable: &available,
			}},
		}}})
		if err != nil {
			t.Fatalf("write available=%d: %v", available, err)
		}
	}
	write(1)
	write(2)

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open hash test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var observations, snapshots int
	if err := db.QueryRow("select count(*) from account_quota_observations").Scan(&observations); err != nil {
		t.Fatalf("count observations: %v", err)
	}
	if err := db.QueryRow("select count(*) from account_quota_snapshots").Scan(&snapshots); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if observations != 2 || snapshots != 2 {
		t.Fatalf("canonical field-only writes were deduplicated: observations=%d snapshots=%d", observations, snapshots)
	}
}

func TestWriteResponseReportsOnlyNewlyPersistedSnapshots(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	entry := WriteEntry{
		Provider: "codex", Account: quotaSnapshotTestAccount(),
		Observation: &ObservationInput{
			Source: "api_query", SourceObservationID: "same-observation",
			ObservedAtMS: 10_000, InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "unknown",
			ModelScopeKind: "all", Source: "api_query", SourceObservationID: "same-observation",
			ObservedAtMS: 10_000, BoundaryAccuracy: "unknown",
		}},
	}
	first, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}})
	if err != nil {
		t.Fatalf("first write: %v", err)
	}
	second, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}})
	if err != nil {
		t.Fatalf("duplicate write: %v", err)
	}
	if first.Items[0].InsertedCount != 1 || second.Items[0].InsertedCount != 0 {
		t.Fatalf("inserted counts = %d, %d; want 1, 0", first.Items[0].InsertedCount, second.Items[0].InsertedCount)
	}
}

func TestWriteResponseCountsSnapshotPersistedOutsideLifecycleOwnerScope(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	window := WindowInput{
		ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "unknown",
		ModelScopeKind: "all", Source: "api_query", BoundaryAccuracy: "unknown",
	}
	write := func(scopeKey, observationID string, observedAtMS int64) WriteResponse {
		t.Helper()
		entry := quotaLifecycleWriteEntryWithObservation(
			"partial", "api_query", observationID, scopeKey, observedAtMS, []WindowInput{window},
		)
		response, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}})
		if err != nil {
			t.Fatalf("write scope %q: %v", scopeKey, err)
		}
		return response
	}

	owner := write("codex:owner-a", "owner-a", 10_000)
	nonOwner := write("codex:owner-b", "owner-b", 11_000)
	duplicate := write("codex:owner-b", "owner-b", 11_000)
	if owner.Items[0].InsertedCount != 1 || nonOwner.Items[0].InsertedCount != 1 ||
		duplicate.Items[0].InsertedCount != 0 {
		t.Fatalf(
			"inserted counts across lifecycle scopes = %d, %d, %d; want 1, 1, 0",
			owner.Items[0].InsertedCount,
			nonOwner.Items[0].InsertedCount,
			duplicate.Items[0].InsertedCount,
		)
	}
}

func TestQueryPreservesDistinctModelScopesWithSharedProviderWindowID(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 100_000)
	account := AccountTarget{
		AuthFileSnapshot:     "antigravity.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "ag-1",
	}
	duration := int64(1_000)
	cycleStart := int64(1_000)
	cycleEnd := cycleStart + duration*1000
	write := func(observedAtMS int64, modelID string, usedPercent float64) {
		t.Helper()
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
			Provider: "antigravity", Account: account, Windows: []WindowInput{{
				ProviderWindowID: "shared-daily", WindowKind: "daily", WindowMode: "fixed",
				ModelScopeKind: "models", ModelIDs: []string{modelID}, Source: "api_query",
				ObservedAtMS: observedAtMS, BoundaryAccuracy: "exact",
				CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
				UsedPercent: &usedPercent,
			}},
		}}}); err != nil {
			t.Fatalf("write %s model scope: %v", modelID, err)
		}
	}
	write(1_000, "model-beta", 70)
	for index := 0; index < 12; index++ {
		write(2_000+int64(index), "model-alpha", 20+float64(index))
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-ag", Provider: "antigravity", Account: account,
	}}})
	if err != nil {
		t.Fatalf("query shared model scopes: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 2 {
		t.Fatalf("shared provider window model scopes = %#v", result)
	}
	byModel := make(map[string]Window)
	for _, window := range result.Items[0].Windows {
		if len(window.ModelIDs) == 1 {
			byModel[window.ModelIDs[0]] = window
		}
	}
	if byModel["model-beta"].UsedPercent == nil || *byModel["model-beta"].UsedPercent != 70 {
		t.Fatalf("model-beta snapshot was assigned or crowded out: %#v", byModel)
	}
}

func TestQueryDoesNotPromoteExpiredOrIncompleteFixedWindow(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 50_000)
	cycleStart := int64(10_000)
	cycleEnd := int64(30_000)
	duration := int64(20)
	used := 80.0
	available := int64(2)
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
			ProviderWindowID: "rate_limit:weekly", WindowKind: "weekly",
			WindowMode: "fixed", ModelScopeKind: "all", Source: "api_query",
			ObservedAtMS: 20_000, BoundaryAccuracy: "exact",
			CycleStartMS: &cycleStart, CycleEndMS: &cycleEnd, DurationSeconds: &duration,
			UsedPercent: &used, ResetCreditsAvailable: &available,
			ResetCredits: []ResetCredit{{ID: "expired-cycle-credit", ExpiresAtMS: 100_000}},
		}},
	}}})
	if err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query snapshot: %v", err)
	}
	if !result.Items[0].Windows[0].Stale {
		t.Fatalf("expired fixed snapshot must be stale: %#v", result.Items[0].Windows[0])
	}
	if result.Items[0].Windows[0].ResetCreditsAvailable != nil ||
		len(result.Items[0].Windows[0].ResetCredits) != 0 {
		t.Fatalf("expired fixed snapshot exposed current reset credits: %#v", result.Items[0].Windows[0])
	}
}

func TestWriteRejectsReliableFixedWindowWithoutCompleteBoundary(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 20_000)
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "claude", Account: AccountTarget{AuthIndex: "auth-1"},
		Windows: []WindowInput{{
			ProviderWindowID: "five_hour", WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "all", Source: "api_query", ObservedAtMS: 10_000,
			BoundaryAccuracy: "exact",
		}},
	}}})
	if err == nil {
		t.Fatal("expected incomplete reliable fixed window to be rejected")
	}
}

func TestWriteUsageEventsPersistsCodexHeaderWindows(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_000)
	service := newQuotaSnapshotTestService(t, observedAtMS+1_000)
	used := 35.0
	resetAfter := 600.0
	minutes := 300.0
	resetAtMS := observedAtMS + int64(resetAfter*1000)
	event := usage.Event{
		TimestampMS:          observedAtMS,
		Provider:             "codex",
		Model:                "gpt-5.6-sol",
		AnalyticsModel:       "gpt-5.6-sol",
		AuthFileSnapshot:     "codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "auth-1",
		AccountSnapshot:      "user@example.com",
		RequestID:            "req-codex-header",
		ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
			PlanType: "plus",
			Primary: &usage.HeaderQuotaWindow{
				UsedPercent:       &used,
				ResetAtMS:         resetAtMS,
				ResetAfterSeconds: &resetAfter,
				WindowMinutes:     &minutes,
			},
		}},
	}
	if err := service.WriteUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatalf("write usage evidence: %v", err)
	}
	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query usage evidence: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
		t.Fatalf("query result = %#v", result)
	}
	window := result.Items[0].Windows[0]
	if window.ProviderWindowID != "five-hour" || window.WindowMode != "fixed" || window.BoundaryAccuracy != "derived" {
		t.Fatalf("codex window = %#v", window)
	}
	if window.CycleEndMS == nil || *window.CycleEndMS != resetAtMS || window.DurationSeconds == nil || *window.DurationSeconds != 18_000 {
		t.Fatalf("codex boundaries = %#v", window)
	}
	if window.Source != "response_header" || window.SourceObservationID != "req-codex-header" {
		t.Fatalf("codex provenance = %#v", window)
	}
}

func TestWriteUsageEventsKeepsCodexMainAndSparkHeaderWindowsIndependent(t *testing.T) {
	const observedAtMS = int64(1_780_000_100_000)
	service := newQuotaSnapshotTestService(t, observedAtMS+2_000)
	mainUsed := 36.0
	sparkUsed := 0.0
	resetAfter := float64(7 * 24 * 60 * 60)
	minutes := float64(7 * 24 * 60)
	mainResetAtMS := observedAtMS + int64(resetAfter*1000)
	sparkResetAtMS := mainResetAtMS + 1_000
	events := []usage.Event{
		{
			TimestampMS:          observedAtMS,
			Provider:             "codex",
			Model:                "gpt-5.6-sol",
			AnalyticsModel:       "gpt-5.6-sol",
			AuthFileSnapshot:     "codex.json",
			AuthProviderSnapshot: "codex",
			AuthIndex:            "auth-1",
			AccountSnapshot:      "user@example.com",
			RequestID:            "req-codex-main-header",
			ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
				PlanType: "plus",
				Primary: &usage.HeaderQuotaWindow{
					UsedPercent: &mainUsed, ResetAtMS: mainResetAtMS,
					ResetAfterSeconds: &resetAfter, WindowMinutes: &minutes,
				},
			}},
		},
		{
			TimestampMS:          observedAtMS + 1_000,
			Provider:             "codex",
			Model:                "my-spark",
			AnalyticsModel:       "my-spark",
			RequestedModel:       "my-spark",
			ResolvedModel:        codexquota.SparkModelID,
			AuthFileSnapshot:     "codex.json",
			AuthProviderSnapshot: "codex",
			AuthIndex:            "auth-1",
			AccountSnapshot:      "user@example.com",
			RequestID:            "req-codex-spark-header",
			ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
				PlanType: "plus",
				Primary: &usage.HeaderQuotaWindow{
					UsedPercent: &sparkUsed, ResetAtMS: sparkResetAtMS,
					ResetAfterSeconds: &resetAfter, WindowMinutes: &minutes,
				},
			}},
		},
	}
	if err := service.WriteUsageEvents(context.Background(), events); err != nil {
		t.Fatalf("write scoped usage evidence: %v", err)
	}
	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query scoped usage evidence: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 2 {
		t.Fatalf("scoped header windows = %#v", result)
	}
	byID := make(map[string]Window, len(result.Items[0].Windows))
	for _, window := range result.Items[0].Windows {
		byID[window.ProviderWindowID] = window
	}
	mainWindow := byID["weekly"]
	if mainWindow.ModelScopeKind != "family" || mainWindow.ModelScopeKey != codexquota.MainScopeKey ||
		mainWindow.UsedPercent == nil || *mainWindow.UsedPercent != mainUsed {
		t.Fatalf("main Header window = %#v", mainWindow)
	}
	sparkWindow := byID["spark-weekly-0"]
	if sparkWindow.ModelScopeKind != "models" || len(sparkWindow.ModelIDs) != 1 ||
		sparkWindow.ModelIDs[0] != codexquota.SparkModelID || sparkWindow.UsedPercent == nil ||
		*sparkWindow.UsedPercent != sparkUsed {
		t.Fatalf("Spark Header window = %#v", sparkWindow)
	}
	hasLegacySparkAlias := false
	for _, alias := range sparkWindow.ProviderWindowAliases {
		if alias == "fast-coding-weekly-0" {
			hasLegacySparkAlias = true
			break
		}
	}
	if !hasLegacySparkAlias {
		t.Fatalf("Spark Header aliases = %#v, want legacy fast-coding alias", sparkWindow.ProviderWindowAliases)
	}
}

func TestWriteUsageEventAndFrontendHeaderObservationUseSameDerivedCycle(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_638)
	service, path := newQuotaSnapshotTestServiceWithPath(t, observedAtMS+1_000)
	used := 35.0
	resetAfter := 600.0
	minutes := 300.0
	resetAtMS := int64(1_780_000_600_000)
	event := usage.Event{
		EventHash:            "zz-header-event",
		TimestampMS:          observedAtMS,
		Provider:             "codex",
		Model:                "gpt-5.6-sol",
		AnalyticsModel:       "gpt-5.6-sol",
		AuthFileSnapshot:     "codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "auth-1",
		AccountSnapshot:      "user@example.com",
		RequestID:            "req-codex-header",
		ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
			PlanType: "plus",
			Primary: &usage.HeaderQuotaWindow{
				UsedPercent:       &used,
				ResetAtMS:         resetAtMS,
				ResetAfterSeconds: &resetAfter,
				WindowMinutes:     &minutes,
			},
		}},
	}
	if err := service.WriteUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatalf("write backend usage evidence: %v", err)
	}

	durationSeconds := int64(18_000)
	cycleStartMS := resetAtMS - durationSeconds*1000
	remaining := 65.0
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Observation: &ObservationInput{
			Source: "response_header", SourceObservationID: event.EventHash,
			ObservedAtMS: observedAtMS, InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "family", ModelScopeKey: "codex_main",
			Source: "response_header", SourceObservationID: event.EventHash,
			ObservedAtMS: observedAtMS, BoundaryAccuracy: "derived",
			CycleStartMS: &cycleStartMS, CycleEndMS: &resetAtMS, DurationSeconds: &durationSeconds,
			UsedPercent: &used, RemainingPercent: &remaining, PlanType: "plus",
		}},
	}}}); err != nil {
		t.Fatalf("write frontend header observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.BoundaryAccuracy != "derived" ||
		window.CurrentCycle.ActualStartMS != cycleStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != resetAtMS {
		t.Fatalf("dual header ingestion changed the derived cycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open dual-ingestion database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count dual-ingestion cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("dual header ingestion created %d cycles, want 1", cycleCount)
	}
}

func TestWritePersistsCanonicalDerivedHeaderBoundaryAcrossIndependentWrites(t *testing.T) {
	const (
		firstObservedAtMS  = int64(1_785_928_574_638)
		secondObservedAtMS = int64(1_785_928_787_294)
	)
	service, path := newQuotaSnapshotTestServiceWithPath(t, secondObservedAtMS+1_000)
	durationSeconds := int64(30 * 24 * 60 * 60)
	firstCycleEndMS := int64(1_788_520_573_000)
	secondCycleEndMS := int64(1_788_520_580_000)
	firstCycleStartMS := firstCycleEndMS - durationSeconds*1000
	secondCycleStartMS := secondCycleEndMS - durationSeconds*1000
	used := 1.0

	for _, input := range []WindowInput{
		{
			ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
			ModelScopeKind: "all", Source: "response_header", SourceObservationID: "persist-first",
			ObservedAtMS: firstObservedAtMS, BoundaryAccuracy: "derived",
			CycleStartMS: &firstCycleStartMS, CycleEndMS: &firstCycleEndMS,
			DurationSeconds: &durationSeconds, UsedPercent: &used,
		},
		{
			ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
			ModelScopeKind: "all", Source: "response_header", SourceObservationID: "persist-second",
			ObservedAtMS: secondObservedAtMS, BoundaryAccuracy: "derived",
			CycleStartMS: &secondCycleStartMS, CycleEndMS: &secondCycleEndMS,
			DurationSeconds: &durationSeconds, UsedPercent: &used,
		},
	} {
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
			Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{input},
		}}}); err != nil {
			t.Fatalf("write header snapshot: %v", err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open quota database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var cycleStartMS, cycleEndMS, storedDuration int64
	var accuracy string
	if err := db.QueryRow(`select cycle_start_ms, cycle_end_ms, duration_seconds, boundary_accuracy
		from account_quota_snapshots
		where source_observation_id = 'persist-second'
		order by id desc limit 1`).Scan(&cycleStartMS, &cycleEndMS, &storedDuration, &accuracy); err != nil {
		t.Fatalf("read persisted second boundary: %v", err)
	}
	if cycleStartMS != firstCycleStartMS || cycleEndMS != firstCycleEndMS ||
		storedDuration != durationSeconds || accuracy != "derived" {
		t.Fatalf(
			"persisted second boundary = start:%d end:%d duration:%d accuracy:%q, want start:%d end:%d duration:%d accuracy:derived",
			cycleStartMS, cycleEndMS, storedDuration, accuracy,
			firstCycleStartMS, firstCycleEndMS, durationSeconds,
		)
	}
}

func TestWriteKeepsBatchLocalBoundaryOrderForSameTimestamp(t *testing.T) {
	const observedAtMS = int64(1_785_928_574_638)
	service, path := newQuotaSnapshotTestServiceWithPath(t, observedAtMS+1_000)
	durationSeconds := int64(30 * 24 * 60 * 60)
	firstCycleEndMS := int64(1_788_520_573_000)
	secondCycleEndMS := firstCycleEndMS + 7_000
	firstCycleStartMS := firstCycleEndMS - durationSeconds*1000
	secondCycleStartMS := secondCycleEndMS - durationSeconds*1000
	used := 1.0

	entries := []WriteEntry{
		{
			Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
				ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
				ModelScopeKind: "all", Source: "response_header", SourceObservationID: "z-batch-first",
				ObservedAtMS: observedAtMS, BoundaryAccuracy: "derived",
				CycleStartMS: &firstCycleStartMS, CycleEndMS: &firstCycleEndMS,
				DurationSeconds: &durationSeconds, UsedPercent: &used,
			}},
		},
		{
			Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
				ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
				ModelScopeKind: "all", Source: "response_header", SourceObservationID: "a-batch-second",
				ObservedAtMS: observedAtMS, BoundaryAccuracy: "derived",
				CycleStartMS: &secondCycleStartMS, CycleEndMS: &secondCycleEndMS,
				DurationSeconds: &durationSeconds, UsedPercent: &used,
			}},
		},
	}
	if _, err := service.Write(context.Background(), WriteRequest{Entries: entries}); err != nil {
		t.Fatalf("write same-timestamp header batch: %v", err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open quota database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rows, err := db.Query(`select source_observation_id, cycle_start_ms, cycle_end_ms
		from account_quota_snapshots
		where source_observation_id in ('z-batch-first', 'a-batch-second')
		order by source_observation_id`)
	if err != nil {
		t.Fatalf("read persisted batch boundaries: %v", err)
	}
	defer func() { _ = rows.Close() }()

	count := 0
	for rows.Next() {
		var sourceObservationID string
		var cycleStartMS, cycleEndMS int64
		if err := rows.Scan(&sourceObservationID, &cycleStartMS, &cycleEndMS); err != nil {
			t.Fatalf("scan persisted batch boundary: %v", err)
		}
		count++
		if cycleStartMS != firstCycleStartMS || cycleEndMS != firstCycleEndMS {
			t.Fatalf(
				"%s persisted boundary = start:%d end:%d, want first input boundary start:%d end:%d",
				sourceObservationID, cycleStartMS, cycleEndMS, firstCycleStartMS, firstCycleEndMS,
			)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate persisted batch boundaries: %v", err)
	}
	if count != 2 {
		t.Fatalf("persisted same-timestamp batch rows = %d, want 2", count)
	}
}

// failingCandidateQuotaSnapshotRepository makes the historical candidate read
// observable and unusable. Write must serve this batch from its own snapshots.
type failingCandidateQuotaSnapshotRepository struct {
	quotasnapshotrepo.Repository
	calls int
	err   error
}

func (r *failingCandidateQuotaSnapshotRepository) ListCandidates(ctx context.Context, accountKey, provider string, limit int) ([]model.AccountQuotaSnapshot, error) {
	r.calls++
	return nil, r.err
}

func TestWriteStabilizesHeaderBoundaryFromCurrentBatchOnly(t *testing.T) {
	const observedAtMS = int64(1_785_928_574_638)
	service, path := newQuotaSnapshotTestServiceWithPath(t, observedAtMS+1_000)
	durationSeconds := int64(18_000)
	cycleEndMS := int64(1_788_520_573_000)
	cycleStartMS := cycleEndMS - durationSeconds*1000
	used := 1.0

	repository := &failingCandidateQuotaSnapshotRepository{
		Repository: service.store.QuotaSnapshots,
		err:        fmt.Errorf("historical candidate read must not run while writing"),
	}
	service.store.QuotaSnapshots = repository

	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Observation: &ObservationInput{
			Source: "response_header", SourceObservationID: "writer-batch-only",
			ObservedAtMS: observedAtMS, InventoryScopeKey: "codex:rate-limits", InventoryMode: "partial",
		},
		Windows: []WindowInput{{
			ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "family", ModelScopeKey: "codex_main",
			Source: "response_header", SourceObservationID: "writer-batch-only",
			ObservedAtMS: observedAtMS, BoundaryAccuracy: "derived",
			CycleStartMS: &cycleStartMS, CycleEndMS: &cycleEndMS,
			DurationSeconds: &durationSeconds, UsedPercent: &used,
		}},
	}}}); err != nil {
		t.Fatalf("write with unavailable historical candidates: %v", err)
	}
	if repository.calls != 0 {
		t.Fatalf("historical candidate reads during Write = %d, want 0", repository.calls)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open quota database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var storedStartMS, storedEndMS, storedDuration int64
	if err := db.QueryRow(`select cycle_start_ms, cycle_end_ms, duration_seconds
		from account_quota_snapshots
		where source_observation_id = 'writer-batch-only'
		order by id desc limit 1`).Scan(&storedStartMS, &storedEndMS, &storedDuration); err != nil {
		t.Fatalf("read persisted batch boundary: %v", err)
	}
	if storedStartMS != cycleStartMS || storedEndMS != cycleEndMS || storedDuration != durationSeconds {
		t.Fatalf(
			"persisted batch boundary = start:%d end:%d duration:%d, want start:%d end:%d duration:%d",
			storedStartMS, storedEndMS, storedDuration, cycleStartMS, cycleEndMS, durationSeconds,
		)
	}
}

func TestWriteQueryStabilizesDerivedCodexHeaderBoundaryWithinCycle(t *testing.T) {
	const (
		firstObservedAtMS  = int64(1_785_928_574_638)
		secondObservedAtMS = int64(1_785_928_787_294)
	)
	service := newQuotaSnapshotTestService(t, secondObservedAtMS+1_000)
	durationSeconds := int64(30 * 24 * 60 * 60)
	firstCycleEndMS := int64(1_788_520_573_000)
	secondCycleEndMS := int64(1_788_520_580_000)
	firstCycleStartMS := firstCycleEndMS - durationSeconds*1000
	secondCycleStartMS := secondCycleEndMS - durationSeconds*1000
	firstUsed := 0.0
	secondUsed := 1.0

	for _, input := range []WindowInput{
		{
			ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
			ModelScopeKind: "all", Source: "response_header", SourceObservationID: "req-first",
			ObservedAtMS: firstObservedAtMS, BoundaryAccuracy: "derived",
			CycleStartMS: &firstCycleStartMS, CycleEndMS: &firstCycleEndMS,
			DurationSeconds: &durationSeconds, UsedPercent: &firstUsed,
		},
		{
			ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
			ModelScopeKind: "all", Source: "response_header", SourceObservationID: "req-second",
			ObservedAtMS: secondObservedAtMS, BoundaryAccuracy: "derived",
			CycleStartMS: &secondCycleStartMS, CycleEndMS: &secondCycleEndMS,
			DurationSeconds: &durationSeconds, UsedPercent: &secondUsed,
		},
	} {
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
			Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{input},
		}}}); err != nil {
			t.Fatalf("write header snapshot: %v", err)
		}
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query header snapshots: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
		t.Fatalf("query result = %#v", result)
	}
	window := result.Items[0].Windows[0]
	if window.CycleStartMS == nil || *window.CycleStartMS != firstCycleStartMS ||
		window.CycleEndMS == nil || *window.CycleEndMS != firstCycleEndMS {
		t.Fatalf("stabilized boundary = %#v", window)
	}
	if window.SourceObservationID != "req-second" || window.UsedPercent == nil || *window.UsedPercent != secondUsed {
		t.Fatalf("latest quota observation was not preserved: %#v", window)
	}
	if quotaSource := window.FieldSources["quota"]; quotaSource.ObservedAtMS != secondObservedAtMS {
		t.Fatalf("stabilized quota source = %#v", quotaSource)
	}
	if boundarySource := window.FieldSources["boundary"]; boundarySource.ObservedAtMS != firstObservedAtMS {
		t.Fatalf("stabilized boundary source = %#v", boundarySource)
	}
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != firstCycleStartMS || window.PreviousCycle != nil {
		t.Fatalf("boundary jitter split one provider cycle: %#v", window)
	}
}

func TestWriteStabilizesDerivedCodexHeaderBoundariesAcrossBatchEntries(t *testing.T) {
	const (
		firstObservedAtMS  = int64(1_785_928_574_638)
		secondObservedAtMS = int64(1_785_928_787_294)
	)
	service := newQuotaSnapshotTestService(t, secondObservedAtMS+1_000)
	durationSeconds := int64(30 * 24 * 60 * 60)
	firstCycleEndMS := int64(1_788_520_573_000)
	secondCycleEndMS := int64(1_788_520_580_000)
	firstCycleStartMS := firstCycleEndMS - durationSeconds*1000
	secondCycleStartMS := secondCycleEndMS - durationSeconds*1000
	firstUsed := 0.0
	secondUsed := 1.0

	entries := []WriteEntry{
		{
			Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
				ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
				ModelScopeKind: "all", Source: "response_header", SourceObservationID: "batch-first",
				ObservedAtMS: firstObservedAtMS, BoundaryAccuracy: "derived",
				CycleStartMS: &firstCycleStartMS, CycleEndMS: &firstCycleEndMS,
				DurationSeconds: &durationSeconds, UsedPercent: &firstUsed,
			}},
		},
		{
			Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{{
				ProviderWindowID: "monthly", WindowKind: "monthly", WindowMode: "fixed",
				ModelScopeKind: "all", Source: "response_header", SourceObservationID: "batch-second",
				ObservedAtMS: secondObservedAtMS, BoundaryAccuracy: "derived",
				CycleStartMS: &secondCycleStartMS, CycleEndMS: &secondCycleEndMS,
				DurationSeconds: &durationSeconds, UsedPercent: &secondUsed,
			}},
		},
	}
	if _, err := service.Write(context.Background(), WriteRequest{Entries: entries}); err != nil {
		t.Fatalf("write batched header snapshots: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["monthly"]
	if window.CycleStartMS == nil || *window.CycleStartMS != firstCycleStartMS ||
		window.CycleEndMS == nil || *window.CycleEndMS != firstCycleEndMS ||
		window.SourceObservationID != "batch-second" || window.UsedPercent == nil ||
		*window.UsedPercent != secondUsed || window.CurrentCycle == nil ||
		window.CurrentCycle.ActualStartMS != firstCycleStartMS || window.PreviousCycle != nil {
		t.Fatalf("batched stabilized boundary = %#v", window)
	}
}

func TestWriteDoesNotStabilizeHeaderBoundaryAcrossModelScopes(t *testing.T) {
	service := newQuotaSnapshotTestService(t, 40_000)
	duration := int64(20)
	firstStart, firstEnd := int64(10_000), int64(30_000)
	secondStart, secondEnd := int64(15_000), int64(35_000)
	used := 10.0

	for _, window := range []WindowInput{
		{
			ProviderWindowID: "shared-window", WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "models", ModelScopeKey: "shared", ModelIDs: []string{"model-a"},
			Source: "response_header", SourceObservationID: "model-a", ObservedAtMS: 15_000,
			BoundaryAccuracy: "derived", CycleStartMS: &firstStart, CycleEndMS: &firstEnd,
			DurationSeconds: &duration, UsedPercent: &used,
		},
		{
			ProviderWindowID: "shared-window", WindowKind: "five_hour", WindowMode: "fixed",
			ModelScopeKind: "models", ModelScopeKey: "shared", ModelIDs: []string{"model-b"},
			Source: "response_header", SourceObservationID: "model-b", ObservedAtMS: 20_000,
			BoundaryAccuracy: "derived", CycleStartMS: &secondStart, CycleEndMS: &secondEnd,
			DurationSeconds: &duration, UsedPercent: &used,
		},
	} {
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
			Provider: "codex", Account: quotaSnapshotTestAccount(), Windows: []WindowInput{window},
		}}}); err != nil {
			t.Fatalf("write scoped header boundary: %v", err)
		}
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query scoped header boundaries: %v", err)
	}
	for _, window := range result.Items[0].Windows {
		if len(window.ModelIDs) == 1 && window.ModelIDs[0] == "model-b" &&
			(window.CycleStartMS == nil || *window.CycleStartMS != secondStart ||
				window.CycleEndMS == nil || *window.CycleEndMS != secondEnd) {
			t.Fatalf("model-b boundary was copied from another scope: %#v", window)
		}
	}
}

func TestWriteUsageEventsKeepsFirstNonZeroAfterProvisionalBoundaryInCurrentCycle(t *testing.T) {
	const (
		firstObservedAtMS  = int64(1_785_928_574_638)
		secondObservedAtMS = int64(1_785_928_707_112)
		firstResetAtMS     = int64(1_788_520_573_000)
		secondResetAtMS    = int64(1_788_520_706_000)
	)
	service := newQuotaSnapshotTestService(t, secondObservedAtMS+1_000)
	windowMinutes := float64(30 * 24 * 60)
	resetAfter := float64(30 * 24 * 60 * 60)
	usedPercents := []float64{0, 1}
	observedAt := []int64{firstObservedAtMS, secondObservedAtMS}
	resetAt := []int64{firstResetAtMS, secondResetAtMS}
	for index := range observedAt {
		usedPercent := usedPercents[index]
		resetAfterSeconds := resetAfter
		event := usage.Event{
			TimestampMS:          observedAt[index],
			Provider:             "codex",
			Model:                "gpt-5.6-sol",
			AnalyticsModel:       "gpt-5.6-sol",
			AuthFileSnapshot:     "codex.json",
			AuthProviderSnapshot: "codex",
			AuthIndex:            "auth-1",
			AccountSnapshot:      "user@example.com",
			RequestID:            fmt.Sprintf("req-first-non-zero-%d", index+1),
			ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
				PlanType: "free",
				Primary: &usage.HeaderQuotaWindow{
					UsedPercent:       &usedPercent,
					ResetAtMS:         resetAt[index],
					ResetAfterSeconds: &resetAfterSeconds,
					WindowMinutes:     &windowMinutes,
				},
			}},
		}
		if err := service.WriteUsageEvents(context.Background(), []usage.Event{event}); err != nil {
			t.Fatalf("write first non-zero quota evidence: %v", err)
		}
	}

	window := queryQuotaLifecycleWindows(t, service, false)["monthly"]
	expectedStartMS := firstResetAtMS - 30*quotaLifecycleDayMS
	if window.CurrentCycle == nil || window.PreviousCycle != nil ||
		window.CurrentCycle.ActualStartMS != expectedStartMS || window.UsedPercent == nil ||
		*window.UsedPercent != 1 || window.SourceObservationID != "req-first-non-zero-2" {
		t.Fatalf("first non-zero quota lifecycle = %#v", window)
	}
}

func TestWriteUsageEventsKeepsProvisionalZeroCodexBoundaryInOneCycle(t *testing.T) {
	const (
		firstObservedAtMS  = int64(1_785_928_574_638)
		secondObservedAtMS = int64(1_785_928_707_112)
		thirdObservedAtMS  = int64(1_785_928_787_294)
		firstResetAtMS     = int64(1_788_520_573_000)
		secondResetAtMS    = int64(1_788_520_706_000)
		thirdResetAtMS     = int64(1_788_520_580_000)
	)
	service := newQuotaSnapshotTestService(t, thirdObservedAtMS+1_000)
	usedPercent := 0.0
	windowMinutes := float64(30 * 24 * 60)
	resetAfterSeconds := []float64{2_592_000, 2_592_000, 2_591_796}
	observedAt := []int64{firstObservedAtMS, secondObservedAtMS, thirdObservedAtMS}
	resetAt := []int64{firstResetAtMS, secondResetAtMS, thirdResetAtMS}
	events := make([]usage.Event, 0, len(observedAt))
	for index := range observedAt {
		resetAfter := resetAfterSeconds[index]
		events = append(events, usage.Event{
			TimestampMS:          observedAt[index],
			Provider:             "codex",
			Model:                "gpt-5.6-sol",
			AnalyticsModel:       "gpt-5.6-sol",
			AuthFileSnapshot:     "codex.json",
			AuthProviderSnapshot: "codex",
			AuthIndex:            "auth-1",
			AccountSnapshot:      "user@example.com",
			RequestID:            fmt.Sprintf("req-provisional-%d", index+1),
			ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
				PlanType: "free",
				Primary: &usage.HeaderQuotaWindow{
					UsedPercent:       &usedPercent,
					ResetAtMS:         resetAt[index],
					ResetAfterSeconds: &resetAfter,
					WindowMinutes:     &windowMinutes,
				},
			}},
		})
	}

	if err := service.WriteUsageEvents(context.Background(), events); err != nil {
		t.Fatalf("write provisional zero quota evidence: %v", err)
	}
	window := queryQuotaLifecycleWindows(t, service, false)["monthly"]
	expectedStartMS := firstResetAtMS - 30*quotaLifecycleDayMS
	if window.CurrentCycle == nil || window.PreviousCycle != nil ||
		window.CurrentCycle.ActualStartMS != expectedStartMS || window.CycleStartMS == nil ||
		*window.CycleStartMS != expectedStartMS || window.LastSeenAtMS != thirdObservedAtMS ||
		window.SourceObservationID != "req-provisional-3" {
		t.Fatalf("provisional zero quota lifecycle = %#v", window)
	}
}

func TestWriteUsageEventsSkipsZeroOnlyCodexHeaderPlaceholder(t *testing.T) {
	const observedAtMS = int64(1_785_928_574_638)
	service := newQuotaSnapshotTestService(t, observedAtMS+1_000)
	zero := 0.0
	monthlyMinutes := float64(30 * 24 * 60)
	monthlySeconds := float64(30 * 24 * 60 * 60)
	monthlyResetAtMS := observedAtMS + int64(monthlySeconds*1000)
	event := usage.Event{
		TimestampMS:          observedAtMS,
		Provider:             "codex",
		Model:                "gpt-5.6-sol",
		AnalyticsModel:       "gpt-5.6-sol",
		AuthFileSnapshot:     "codex.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "auth-1",
		AccountSnapshot:      "user@example.com",
		RequestID:            "req-zero-placeholder",
		ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
			Primary: &usage.HeaderQuotaWindow{
				UsedPercent: &zero, ResetAtMS: monthlyResetAtMS,
				ResetAfterSeconds: &monthlySeconds, WindowMinutes: &monthlyMinutes,
			},
			Secondary: &usage.HeaderQuotaWindow{
				UsedPercent: &zero, ResetAfterSeconds: &zero, WindowMinutes: &zero,
			},
		}},
	}
	if err := service.WriteUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatalf("write usage evidence: %v", err)
	}
	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query usage evidence: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 || result.Items[0].Windows[0].ProviderWindowID != "monthly" {
		t.Fatalf("zero-only secondary placeholder was persisted: %#v", result)
	}

	legacyAccount := quotaSnapshotTestAccount()
	legacyAccount.AuthIndex = "auth-legacy-placeholder"
	remaining := 100.0
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		Provider: "codex", Account: legacyAccount, Windows: []WindowInput{{
			ProviderWindowID: "secondary", WindowKind: "unknown", WindowMode: "unknown",
			ModelScopeKind: "all", Source: "response_header", ObservedAtMS: observedAtMS,
			BoundaryAccuracy: "unknown", UsedPercent: &zero, RemainingPercent: &remaining,
		}},
	}}}); err != nil {
		t.Fatalf("seed legacy placeholder: %v", err)
	}
	legacyResult, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-legacy", Provider: "codex", Account: legacyAccount,
	}}})
	if err != nil {
		t.Fatalf("query legacy placeholder: %v", err)
	}
	if len(legacyResult.Items) != 1 || len(legacyResult.Items[0].Windows) != 0 {
		t.Fatalf("legacy zero-only placeholder remained visible: %#v", legacyResult)
	}
}

func TestWriteUsageEventsPersistsOnlyExplicitXAIProviderUsage(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_000)
	service := newQuotaSnapshotTestService(t, observedAtMS+1_000)
	actual := int64(1_000_000)
	limit := int64(1_000_000)
	remaining := int64(0)
	event := usage.Event{
		TimestampMS:          observedAtMS,
		Provider:             "xai",
		AuthFileSnapshot:     "xai.json",
		AuthProviderSnapshot: "xai",
		AuthIndex:            "auth-xai",
		RequestID:            "req-xai-body",
		ResponseMetadata: &usage.ResponseHeaderMetadata{
			RateLimit: &usage.HeaderRateLimitMetadata{Requests: &usage.HeaderRateLimitBucket{}},
			ProviderUsage: &usage.ProviderUsageMetadata{
				Provider: "xai", Kind: usage.ProviderUsageKindIncludedFree,
				WindowKind: usage.ProviderUsageWindowRolling24H,
				Source:     usage.ProviderUsageSourceBody, Model: "grok-4.5-build-free",
				ObservedAtMS: observedAtMS, Actual: &actual, Limit: &limit, Remaining: &remaining,
			},
		},
	}
	if err := service.WriteUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatalf("write xai evidence: %v", err)
	}
	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-xai", Provider: "xai", Account: AccountTarget{
			AuthFileSnapshot: "xai.json", AuthProviderSnapshot: "xai", AuthIndex: "auth-xai",
		},
	}}})
	if err != nil {
		t.Fatalf("query xai evidence: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
		t.Fatalf("query result = %#v", result)
	}
	window := result.Items[0].Windows[0]
	if window.WindowMode != "rolling" || window.ProviderWindowID != "included-free-rolling-24h" || window.DurationSeconds == nil || *window.DurationSeconds != 86_400 {
		t.Fatalf("xai window = %#v", window)
	}
	if window.ModelScopeKind != "models" || len(window.ModelIDs) != 1 || window.ModelIDs[0] != "grok-4.5-build-free" {
		t.Fatalf("xai model scope = %#v", window)
	}

	transportOnly := event
	transportOnly.AuthIndex = "auth-transport-only"
	transportOnly.ResponseMetadata = &usage.ResponseHeaderMetadata{
		RateLimit: &usage.HeaderRateLimitMetadata{Requests: &usage.HeaderRateLimitBucket{}},
	}
	if err := service.WriteUsageEvents(context.Background(), []usage.Event{transportOnly}); err != nil {
		t.Fatalf("write transport-only evidence: %v", err)
	}
	transportResult, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-transport", Provider: "xai", Account: AccountTarget{
			AuthFileSnapshot: "xai.json", AuthProviderSnapshot: "xai", AuthIndex: "auth-transport-only",
		},
	}}})
	if err != nil {
		t.Fatalf("query transport-only evidence: %v", err)
	}
	if len(transportResult.Items[0].Windows) != 0 {
		t.Fatalf("transport rate-limit headers became quota snapshots: %#v", transportResult)
	}
}

func TestWriteCodexInspectionResultRequiresNormalizedResetBoundary(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_000)
	service := newQuotaSnapshotTestService(t, observedAtMS+1_000)
	duration := float64(18_000)
	used := 60.0
	result := model.CodexInspectionResult{
		ID: 7, RunID: 3, Provider: "codex", FileName: "codex.json", AuthIndex: "auth-1",
		AccountSnapshot: "user@example.com", CreatedAtMS: observedAtMS, PlanType: "plus",
		QuotaWindows: []model.CodexInspectionQuotaWindow{
			{ID: "five-hour", UsedPercent: &used, ResetLabel: "08/04 12:00", LimitWindowSeconds: &duration},
			{ID: "weekly", UsedPercent: &used, ResetAtMS: observedAtMS + 604_800_000, ResetAccuracy: "exact", LimitWindowSeconds: float64Pointer(604_800)},
			{ID: "monthly", UsedPercent: &used, ResetAtMS: observedAtMS + 2_592_000_000, ResetAccuracy: "estimated", LimitWindowSeconds: float64Pointer(2_592_000)},
		},
	}
	if err := service.WriteCodexInspectionResult(context.Background(), result); err != nil {
		t.Fatalf("write inspection evidence: %v", err)
	}
	query, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-1", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query inspection evidence: %v", err)
	}
	if len(query.Items[0].Windows) != 3 {
		t.Fatalf("inspection windows = %#v", query)
	}
	byID := map[string]Window{}
	for _, window := range query.Items[0].Windows {
		byID[window.ProviderWindowID] = window
	}
	if byID["five-hour"].WindowMode != "unknown" || byID["five-hour"].BoundaryAccuracy != "unknown" {
		t.Fatalf("label-only boundary was trusted: %#v", byID["five-hour"])
	}
	if byID["weekly"].WindowMode != "fixed" || byID["weekly"].BoundaryAccuracy != "exact" {
		t.Fatalf("normalized boundary was not trusted: %#v", byID["weekly"])
	}
	if byID["monthly"].WindowMode != "fixed" || byID["monthly"].BoundaryAccuracy != "derived" {
		t.Fatalf("estimated reset was not normalized into a derived boundary: %#v", byID["monthly"])
	}
}

func TestWriteCodexInspectionResultReclassifiesLegacyScopedAllScope(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_000)
	service := newQuotaSnapshotTestService(t, observedAtMS+1_000)
	statusCode := 200
	duration := float64(7 * 24 * 60 * 60)
	used := 0.0
	result := model.CodexInspectionResult{
		ID: 8, RunID: 4, Provider: "codex", FileName: "codex.json", AuthIndex: "auth-1",
		AccountSnapshot: "user@example.com", CreatedAtMS: observedAtMS, PlanType: "plus",
		StatusCode: &statusCode, QuotaInventoryObserved: true,
		QuotaWindows: []model.CodexInspectionQuotaWindow{{
			ID: "gpt-5-3-codex-spark-weekly-0", UsedPercent: &used,
			ResetAtMS: observedAtMS + 604_800_000, ResetAccuracy: "exact",
			LimitWindowSeconds: &duration,
			ModelScope:         &model.CodexInspectionQuotaModelScope{Kind: "all", Complete: true},
		}},
	}
	if err := service.WriteCodexInspectionResult(context.Background(), result); err != nil {
		t.Fatalf("write legacy scoped inspection evidence: %v", err)
	}
	query, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-legacy-scoped", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query legacy scoped inspection evidence: %v", err)
	}
	if len(query.Items) != 1 || len(query.Items[0].Windows) != 1 {
		t.Fatalf("legacy scoped inspection windows = %#v", query)
	}
	window := query.Items[0].Windows[0]
	if window.ProviderWindowID != "spark-weekly-0" || window.ModelScopeKind != "models" ||
		len(window.ModelIDs) != 1 || window.ModelIDs[0] != codexquota.SparkModelID {
		t.Fatalf("legacy scoped inspection scope = %#v", window)
	}
}

func TestWriteCodexInspectionResultPersistsCompleteEmptyInventory(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_000)
	service := newQuotaSnapshotTestService(t, observedAtMS+24*60*60*1000)
	duration := float64(18_000)
	used := 25.0
	base := model.CodexInspectionResult{
		Provider: "codex", FileName: "codex.json", AuthIndex: "auth-1",
		AccountSnapshot: "user@example.com", PlanType: "plus",
	}
	okStatus := http.StatusOK
	initial := base
	initial.ID = 1
	initial.RunID = 1
	initial.CreatedAtMS = observedAtMS
	initial.StatusCode = &okStatus
	initial.QuotaWindows = []model.CodexInspectionQuotaWindow{{
		ID: "five-hour", UsedPercent: &used, ResetAtMS: observedAtMS + 18_000_000,
		ResetAccuracy: "exact", LimitWindowSeconds: &duration,
	}}
	if err := service.WriteCodexInspectionResult(context.Background(), initial); err != nil {
		t.Fatalf("write initial inspection inventory: %v", err)
	}

	failedEmpty := base
	failedEmpty.ID = 2
	failedEmpty.RunID = 2
	failedEmpty.CreatedAtMS = observedAtMS + 500
	failedEmpty.Error = "temporary request failure"
	failedEmpty.ErrorKind = "request_error"
	if err := service.WriteCodexInspectionResult(context.Background(), failedEmpty); err != nil {
		t.Fatalf("write failed empty inspection inventory: %v", err)
	}
	if active := queryQuotaLifecycleWindows(t, service, false)["five-hour"]; active.Availability != "active" {
		t.Fatalf("failed empty inspection changed availability = %#v", active)
	}

	firstEmpty := base
	firstEmpty.ID = 3
	firstEmpty.RunID = 3
	firstEmpty.CreatedAtMS = observedAtMS + 1_000
	firstEmpty.StatusCode = &okStatus
	firstEmpty.QuotaWindowsJSON = "[]"
	if err := service.WriteCodexInspectionResult(context.Background(), firstEmpty); err != nil {
		t.Fatalf("write first empty inspection inventory: %v", err)
	}
	pending := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if pending.Availability != "pending_absent" {
		t.Fatalf("first empty inspection availability = %#v", pending)
	}

	secondEmpty := base
	secondEmpty.ID = 4
	secondEmpty.RunID = 4
	secondEmpty.CreatedAtMS = observedAtMS + 2_000
	secondEmpty.QuotaWindowsJSON = "[]"
	secondEmpty.StatusCode = &okStatus
	if err := service.WriteCodexInspectionResult(context.Background(), secondEmpty); err != nil {
		t.Fatalf("write second empty inspection inventory: %v", err)
	}
	if windows := queryQuotaLifecycleWindows(t, service, false); len(windows) != 0 {
		t.Fatalf("confirmed empty inspection inventory = %#v", windows)
	}
}

func TestWriteCodexInspectionResultKeepsFailedPartialInventoryActive(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_000)
	service, path := newQuotaSnapshotTestServiceWithPath(t, observedAtMS+24*60*60*1000)
	fiveHourDuration := float64(5 * 60 * 60)
	weeklyDuration := float64(7 * 24 * 60 * 60)
	fiveHourUsed := 20.0
	weeklyUsed := 30.0
	okStatus := http.StatusOK
	failedStatus := http.StatusInternalServerError

	initial := model.CodexInspectionResult{
		ID: 1, RunID: 1, Provider: "codex", FileName: "codex.json", AuthIndex: "auth-1",
		AccountSnapshot: "user@example.com", CreatedAtMS: observedAtMS, StatusCode: &okStatus,
		QuotaWindows: []model.CodexInspectionQuotaWindow{
			{
				ID: "five-hour", UsedPercent: &fiveHourUsed, ResetAtMS: observedAtMS + int64(fiveHourDuration)*1000,
				ResetAccuracy: "exact", LimitWindowSeconds: &fiveHourDuration,
			},
			{
				ID: "weekly", UsedPercent: &weeklyUsed, ResetAtMS: observedAtMS + int64(weeklyDuration)*1000,
				ResetAccuracy: "exact", LimitWindowSeconds: &weeklyDuration,
			},
		},
	}
	if err := service.WriteCodexInspectionResult(context.Background(), initial); err != nil {
		t.Fatalf("write initial inspection inventory: %v", err)
	}

	for index := 1; index <= 2; index++ {
		failed := initial
		failed.ID = int64(index + 1)
		failed.RunID = int64(index + 1)
		failed.CreatedAtMS = observedAtMS + int64(index)*1_000
		failed.StatusCode = &failedStatus
		failed.ErrorKind = "http_status"
		failed.QuotaWindows = []model.CodexInspectionQuotaWindow{initial.QuotaWindows[1]}
		if err := service.WriteCodexInspectionResult(context.Background(), failed); err != nil {
			t.Fatalf("write failed partial inspection inventory %d: %v", index, err)
		}
	}

	windows := queryQuotaLifecycleWindows(t, service, false)
	if windows["five-hour"].Availability != "active" || windows["weekly"].Availability != "active" {
		t.Fatalf("failed partial inspections changed lifecycle availability = %#v", windows)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open failed-inspection test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var partialCount int
	if err := db.QueryRow(`select count(*) from account_quota_observations
		where source = 'inspection' and inventory_mode = 'partial' and observed_at_ms > ?`,
		observedAtMS,
	).Scan(&partialCount); err != nil {
		t.Fatalf("count failed partial inspection observations: %v", err)
	}
	if partialCount != 2 {
		t.Fatalf("failed partial inspection observation count = %d, want 2", partialCount)
	}
}

func TestWriteCodexInspectionResultKeepsSuccessfulSupplementalInventoryPartial(t *testing.T) {
	const observedAtMS = int64(1_780_000_000_000)
	service := newQuotaSnapshotTestService(t, observedAtMS+24*60*60*1000)
	fiveHourDuration := float64(5 * 60 * 60)
	weeklyDuration := float64(7 * 24 * 60 * 60)
	used := 20.0
	okStatus := http.StatusOK
	initial := model.CodexInspectionResult{
		ID: 1, RunID: 1, Provider: "codex", FileName: "codex.json", AuthIndex: "auth-1",
		AccountSnapshot: "user@example.com", CreatedAtMS: observedAtMS, StatusCode: &okStatus,
		QuotaInventoryObserved: true,
		QuotaWindows: []model.CodexInspectionQuotaWindow{
			{
				ID: "five-hour", UsedPercent: &used,
				ResetAtMS:     observedAtMS + int64(fiveHourDuration)*1000,
				ResetAccuracy: "exact", LimitWindowSeconds: &fiveHourDuration,
			},
			{
				ID: "weekly", UsedPercent: &used,
				ResetAtMS:     observedAtMS + int64(weeklyDuration)*1000,
				ResetAccuracy: "exact", LimitWindowSeconds: &weeklyDuration,
			},
		},
	}
	if err := service.WriteCodexInspectionResult(context.Background(), initial); err != nil {
		t.Fatalf("write complete primary inspection inventory: %v", err)
	}

	for index := 1; index <= 2; index++ {
		partial := model.CodexInspectionResult{
			ID: int64(index + 1), RunID: int64(index + 1), Provider: "codex",
			FileName: "codex.json", AuthIndex: "auth-1", AccountSnapshot: "user@example.com",
			CreatedAtMS: observedAtMS + int64(index)*1_000, StatusCode: &okStatus,
			QuotaWindows: []model.CodexInspectionQuotaWindow{{
				ID: "code-review-five-hour", UsedPercent: &used,
				ResetAtMS:     observedAtMS + int64(fiveHourDuration)*1000,
				ResetAccuracy: "exact", LimitWindowSeconds: &fiveHourDuration,
			}},
		}
		if err := service.WriteCodexInspectionResult(context.Background(), partial); err != nil {
			t.Fatalf("write successful supplemental inspection inventory %d: %v", index, err)
		}
	}

	windows := queryQuotaLifecycleWindows(t, service, false)
	for _, id := range []string{"five-hour", "weekly", "code-review-five-hour"} {
		if window, ok := windows[id]; !ok || window.Availability != "active" {
			t.Fatalf("successful supplemental inspection changed %s lifecycle: %#v", id, windows)
		}
	}
}

func float64Pointer(value float64) *float64 {
	return &value
}

const (
	quotaLifecycleBaseMS = int64(1_800_000_000_000)
	quotaLifecycleHourMS = int64(60 * 60 * 1000)
	quotaLifecycleDayMS  = int64(24 * 60 * 60 * 1000)
)

func TestQuotaLifecycleOrdersBatchAndKeepsReplayedObservationHistorical(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+10*quotaLifecycleDayMS)
	olderStartMS := quotaLifecycleBaseMS - 7*quotaLifecycleDayMS
	older := quotaLifecycleFixedWindow("weekly", "weekly", olderStartMS, 7*24*60*60, 80)
	current := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	olderObservedAtMS := quotaLifecycleBaseMS + quotaLifecycleHourMS
	currentObservedAtMS := quotaLifecycleBaseMS + 4*quotaLifecycleHourMS

	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntry("complete", currentObservedAtMS, []WindowInput{current}),
		quotaLifecycleWriteEntry("complete", olderObservedAtMS, []WindowInput{older}),
	}})
	if err != nil {
		t.Fatalf("write out-of-order quota batch: %v", err)
	}
	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.LastSeenAtMS != currentObservedAtMS || window.CurrentCycle == nil ||
		window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS || window.UsedPercent == nil ||
		*window.UsedPercent != 20 {
		t.Fatalf("ordered quota lifecycle = %#v", window)
	}

	replayedStartMS := quotaLifecycleBaseMS - 14*quotaLifecycleDayMS
	replayed := quotaLifecycleFixedWindow("weekly", "weekly", replayedStartMS, 7*24*60*60, 95)
	replayedObservedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	writeQuotaLifecycleObservation(t, service, "complete", replayedObservedAtMS, []WindowInput{replayed})

	window = queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.LastSeenAtMS != currentObservedAtMS || window.CurrentCycle == nil ||
		window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS || window.UsedPercent == nil ||
		*window.UsedPercent != 20 || window.ActivationGeneration != 1 {
		t.Fatalf("replayed quota observation changed current lifecycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open quota lifecycle test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var lifecycleApplied int
	var logicalWindowID sql.NullInt64
	if err := db.QueryRow(`select o.lifecycle_applied, s.logical_window_id
		from account_quota_observations o
		join account_quota_snapshots s on s.observation_id = o.id
		where o.source_observation_id = ?`,
		fmt.Sprintf("observation-%d", replayedObservedAtMS),
	).Scan(&lifecycleApplied, &logicalWindowID); err != nil {
		t.Fatalf("read replayed quota evidence: %v", err)
	}
	if lifecycleApplied != 0 || logicalWindowID.Valid {
		t.Fatalf("replayed quota evidence lifecycle_applied=%d logical_window_id=%#v", lifecycleApplied, logicalWindowID)
	}
}

func TestQuotaLifecycleKeepsNewerCompleteStateWhenOlderHeaderUsesImplicitObservation(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	newerObservedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	olderObservedAtMS := quotaLifecycleBaseMS + quotaLifecycleHourMS
	newer := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	older := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 80)

	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "inspection", "inspection-newer", "codex:rate-limits", newerObservedAtMS, []WindowInput{newer},
		),
	}})
	if err != nil {
		t.Fatalf("write newer complete quota observation: %v", err)
	}
	older.Source = "response_header"
	older.SourceObservationID = "header-older"
	older.ObservedAtMS = olderObservedAtMS
	_, err = service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Windows: []WindowInput{older},
	}}})
	if err != nil {
		t.Fatalf("write older implicit header observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.LastSeenAtMS != newerObservedAtMS || window.UsedPercent == nil || *window.UsedPercent != 20 {
		t.Fatalf("older implicit header observation changed lifecycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open implicit-header test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var inventoryScopeKey string
	var lifecycleApplied int
	if err := db.QueryRow(`select inventory_scope_key, lifecycle_applied
		from account_quota_observations where source_observation_id = 'header-older'`).Scan(
		&inventoryScopeKey,
		&lifecycleApplied,
	); err != nil {
		t.Fatalf("read implicit header observation: %v", err)
	}
	if inventoryScopeKey != "codex:rate-limits" || lifecycleApplied != 0 {
		t.Fatalf("implicit header observation scope=%q lifecycle_applied=%d", inventoryScopeKey, lifecycleApplied)
	}
}

func TestQuotaLifecycleSameTimestampAuthorityIsRequestOrderIndependent(t *testing.T) {
	orders := []struct {
		name    string
		entries []WriteEntry
	}{
		{name: "low-then-high"},
		{name: "high-then-low"},
	}
	for _, testCase := range orders {
		t.Run(testCase.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
			observedAtMS := quotaLifecycleBaseMS + quotaLifecycleHourMS
			low := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 80)
			high := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
			lowEntry := quotaLifecycleWriteEntryWithObservation(
				"partial", "response_header", "header-same-ms", "codex:rate-limits", observedAtMS, []WindowInput{low},
			)
			highEntry := quotaLifecycleWriteEntryWithObservation(
				"complete", "inspection", "inspection-same-ms", "codex:rate-limits", observedAtMS, []WindowInput{high},
			)
			entries := []WriteEntry{lowEntry, highEntry}
			if testCase.name == "high-then-low" {
				entries = []WriteEntry{highEntry, lowEntry}
			}
			for _, entry := range entries {
				if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
					t.Fatalf("write same-timestamp observation: %v", err)
				}
			}

			window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
			if window.Source != "inspection" || window.UsedPercent == nil || *window.UsedPercent != 20 {
				t.Fatalf("same-timestamp authority result = %#v", window)
			}
		})
	}
}

func TestQuotaLifecycleSameTimestampHigherAuthorityDoesNotCreateFalseReactivation(t *testing.T) {
	for _, order := range []string{"low-then-high", "high-then-low"} {
		t.Run(order, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
			weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
			writeQuotaLifecycleObservation(
				t,
				service,
				"complete",
				quotaLifecycleBaseMS+quotaLifecycleHourMS,
				[]WindowInput{weekly},
			)

			observedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
			low := quotaLifecycleWriteEntryWithObservation(
				"delta",
				"response_header",
				"header-remove-same-ms",
				"codex:quota-windows",
				observedAtMS,
				nil,
			)
			low.RemovedWindows = []RemovedWindowInput{{
				ProviderWindowID: "weekly",
				ModelScopeKind:   "all",
			}}
			high := quotaLifecycleWriteEntryWithObservation(
				"complete",
				"inspection",
				"inspection-present-same-ms",
				"codex:quota-windows",
				observedAtMS,
				[]WindowInput{weekly},
			)
			entries := []WriteEntry{low, high}
			if order == "high-then-low" {
				entries = []WriteEntry{high, low}
			}
			for _, entry := range entries {
				if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
					t.Fatalf("write same-timestamp lifecycle observation: %v", err)
				}
			}

			window := queryQuotaLifecycleWindows(t, service, true)["weekly"]
			if window.Availability != "active" || window.ActivationGeneration != 1 ||
				window.DeactivatedAtMS != nil || window.CurrentCycle == nil || window.PreviousCycle != nil ||
				window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS {
				t.Fatalf("same-timestamp authority created a false reactivation: %#v", window)
			}
		})
	}
}

func TestQuotaLifecycleSameTimestampHigherAuthorityDeltaRestoresContainerRelationship(t *testing.T) {
	for _, order := range []string{"low-then-high", "high-then-low"} {
		t.Run(order, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
			weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
			fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 10)
			fiveHour.RelationshipKind = "concurrent_subwindow"
			fiveHour.ContainerWindowID = "weekly"
			writeQuotaLifecycleObservation(
				t,
				service,
				"complete",
				quotaLifecycleBaseMS+quotaLifecycleHourMS,
				[]WindowInput{fiveHour, weekly},
			)

			observedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
			low := quotaLifecycleWriteEntryWithObservation(
				"delta",
				"response_header",
				"header-remove-before-delta-restore",
				"codex:quota-windows",
				observedAtMS,
				nil,
			)
			low.RemovedWindows = []RemovedWindowInput{{
				ProviderWindowID: "weekly",
				ModelScopeKind:   "all",
			}}
			high := quotaLifecycleWriteEntryWithObservation(
				"delta",
				"inspection",
				"inspection-present-delta-same-ms",
				"codex:quota-windows",
				observedAtMS,
				[]WindowInput{weekly},
			)
			entries := []WriteEntry{low, high}
			if order == "high-then-low" {
				entries = []WriteEntry{high, low}
			}
			for _, entry := range entries {
				if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
					t.Fatalf("write same-timestamp delta restoration: %v", err)
				}
			}

			windows := queryQuotaLifecycleWindows(t, service, true)
			parent := windows["weekly"]
			child := windows["five-hour"]
			if parent.Availability != "active" || parent.ActivationGeneration != 1 ||
				parent.DeactivatedAtMS != nil || parent.CurrentCycle == nil || parent.PreviousCycle != nil {
				t.Fatalf("same-timestamp delta restoration lifecycle = %#v", parent)
			}
			if child.RelationshipKind != "concurrent_subwindow" || child.ContainerWindowID != "weekly" ||
				child.CurrentCycle == nil || child.CurrentCycle.ParentCycleID == nil ||
				*child.CurrentCycle.ParentCycleID != parent.CurrentCycle.ID {
				t.Fatalf("same-timestamp delta restoration relationship: child=%#v parent=%#v", child, parent)
			}
		})
	}
}

func TestQuotaLifecycleSameTimestampCompleteOmissionSupersedesLowerDeltaRemoval(t *testing.T) {
	for _, order := range []string{"low-then-high", "high-then-low"} {
		t.Run(order, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
			weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
			fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 10)
			fiveHour.RelationshipKind = "concurrent_subwindow"
			fiveHour.ContainerWindowID = "weekly"
			writeQuotaLifecycleObservation(
				t,
				service,
				"complete",
				quotaLifecycleBaseMS+quotaLifecycleHourMS,
				[]WindowInput{fiveHour, weekly},
			)

			observedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
			low := quotaLifecycleWriteEntryWithObservation(
				"delta",
				"response_header",
				"header-remove-before-omission",
				"codex:quota-windows",
				observedAtMS,
				nil,
			)
			low.RemovedWindows = []RemovedWindowInput{{
				ProviderWindowID: "weekly",
				ModelScopeKind:   "all",
			}}
			childWithoutRelationship := fiveHour
			childWithoutRelationship.RelationshipKind = ""
			childWithoutRelationship.ContainerWindowID = ""
			high := quotaLifecycleWriteEntryWithObservation(
				"complete",
				"inspection",
				"inspection-omission-same-ms",
				"codex:quota-windows",
				observedAtMS,
				[]WindowInput{childWithoutRelationship},
			)
			entries := []WriteEntry{low, high}
			if order == "high-then-low" {
				entries = []WriteEntry{high, low}
			}
			for _, entry := range entries {
				if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
					t.Fatalf("write same-timestamp omission observation: %v", err)
				}
			}

			windows := queryQuotaLifecycleWindows(t, service, true)
			parent := windows["weekly"]
			child := windows["five-hour"]
			if parent.Availability != "pending_absent" || parent.ActivationGeneration != 1 ||
				parent.MissingSinceMS == nil || *parent.MissingSinceMS != observedAtMS ||
				parent.DeactivatedAtMS != nil || parent.CurrentCycle == nil || parent.PreviousCycle != nil {
				t.Fatalf("same-timestamp complete omission lifecycle = %#v", parent)
			}
			if child.RelationshipKind != "concurrent_subwindow" || child.ContainerWindowID != "weekly" ||
				child.CurrentCycle == nil || parent.CurrentCycle == nil || child.CurrentCycle.ParentCycleID == nil ||
				*child.CurrentCycle.ParentCycleID != parent.CurrentCycle.ID {
				t.Fatalf("same-timestamp complete omission relationship: child=%#v parent=%#v", child, parent)
			}
		})
	}
}

func TestQuotaLifecycleSameTimestampOmissionKeepsEarlierAbsenceConfirmation(t *testing.T) {
	for _, order := range []string{"low-then-high", "high-then-low"} {
		t.Run(order, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
			weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
			writeQuotaLifecycleObservation(
				t,
				service,
				"complete",
				quotaLifecycleBaseMS+quotaLifecycleHourMS,
				[]WindowInput{weekly},
			)
			firstMissingAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
			writeQuotaLifecycleObservation(t, service, "complete", firstMissingAtMS, nil)

			confirmedAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
			low := quotaLifecycleWriteEntryWithObservation(
				"delta",
				"response_header",
				"header-remove-after-missing",
				"codex:quota-windows",
				confirmedAtMS,
				nil,
			)
			low.RemovedWindows = []RemovedWindowInput{{
				ProviderWindowID: "weekly",
				ModelScopeKind:   "all",
			}}
			high := quotaLifecycleWriteEntryWithObservation(
				"complete",
				"inspection",
				"inspection-confirm-after-missing",
				"codex:quota-windows",
				confirmedAtMS,
				nil,
			)
			entries := []WriteEntry{low, high}
			if order == "high-then-low" {
				entries = []WriteEntry{high, low}
			}
			for _, entry := range entries {
				if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
					t.Fatalf("write same-timestamp confirmed omission: %v", err)
				}
			}

			window := queryQuotaLifecycleWindows(t, service, true)["weekly"]
			if window.Availability != "inactive" || window.ActivationGeneration != 1 ||
				window.MissingSinceMS == nil || *window.MissingSinceMS != firstMissingAtMS ||
				window.DeactivatedAtMS == nil || *window.DeactivatedAtMS != firstMissingAtMS ||
				window.CurrentCycle != nil {
				t.Fatalf("same-timestamp confirmed omission lost prior absence: %#v", window)
			}
		})
	}
}

func TestQuotaLifecycleCountsCompleteOmissionsOncePerTimestamp(t *testing.T) {
	orders := []struct {
		name         string
		firstSource  string
		firstID      string
		secondSource string
		secondID     string
	}{
		{
			name: "low-then-high", firstSource: "api_query", firstID: "api-missing",
			secondSource: "inspection", secondID: "inspection-missing",
		},
		{
			name: "high-then-low", firstSource: "inspection", firstID: "inspection-missing",
			secondSource: "api_query", secondID: "api-missing",
		},
	}
	for _, testCase := range orders {
		t.Run(testCase.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
			weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
			presentAtMS := quotaLifecycleBaseMS + quotaLifecycleHourMS
			missingAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
			confirmedAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS

			entries := []WriteEntry{
				quotaLifecycleWriteEntryWithObservation(
					"complete", "inspection", "inspection-present", "codex:rate-limits", presentAtMS, []WindowInput{weekly},
				),
				quotaLifecycleWriteEntryWithObservation(
					"complete", testCase.firstSource, testCase.firstID, "codex:rate-limits", missingAtMS, nil,
				),
				quotaLifecycleWriteEntryWithObservation(
					"complete", testCase.secondSource, testCase.secondID, "codex:rate-limits", missingAtMS, nil,
				),
			}
			for _, entry := range entries {
				if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
					t.Fatalf("write quota lifecycle observation: %v", err)
				}
			}

			pending := queryQuotaLifecycleWindows(t, service, true)["weekly"]
			if pending.Availability != "pending_absent" || pending.MissingSinceMS == nil ||
				*pending.MissingSinceMS != missingAtMS || pending.DeactivatedAtMS != nil {
				t.Fatalf("same-timestamp omissions retired window = %#v", pending)
			}

			if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
				quotaLifecycleWriteEntryWithObservation(
					"complete", "inspection", "inspection-confirmed", "codex:rate-limits", confirmedAtMS, nil,
				),
			}}); err != nil {
				t.Fatalf("confirm quota window omission: %v", err)
			}
			inactive := queryQuotaLifecycleWindows(t, service, true)["weekly"]
			if inactive.Availability != "inactive" || inactive.DeactivatedAtMS == nil ||
				*inactive.DeactivatedAtMS != missingAtMS {
				t.Fatalf("distinct-timestamp omission did not retire window = %#v", inactive)
			}
		})
	}
}

func TestQuotaLifecyclePartialCrossScopeDoesNotMoveInventoryOwnershipOrTime(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	completeObservedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	partialObservedAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	complete := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	partial := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS+quotaLifecycleDayMS, 7*24*60*60, 80)

	for _, entry := range []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "inspection", "inventory-owner", "codex:rate-limits", completeObservedAtMS, []WindowInput{complete},
		),
		quotaLifecycleWriteEntryWithObservation(
			"partial", "response_header", "cross-scope-partial", "codex:legacy-header", partialObservedAtMS, []WindowInput{partial},
		),
	} {
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
			t.Fatalf("write cross-scope lifecycle observation: %v", err)
		}
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.LastSeenAtMS != completeObservedAtMS || window.UsedPercent == nil || *window.UsedPercent != 20 ||
		window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS ||
		window.CurrentCycle.ScheduledEndMS == nil ||
		*window.CurrentCycle.ScheduledEndMS != quotaLifecycleBaseMS+7*quotaLifecycleDayMS {
		t.Fatalf("cross-scope partial changed current lifecycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open cross-scope test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var inventoryScopeKey string
	var lastSeenAtMS int64
	if err := db.QueryRow(`select inventory_scope_key, last_seen_at_ms
		from account_quota_windows where provider_window_id = 'weekly'`).Scan(
		&inventoryScopeKey,
		&lastSeenAtMS,
	); err != nil {
		t.Fatalf("read cross-scope logical window: %v", err)
	}
	if inventoryScopeKey != "codex:rate-limits" || lastSeenAtMS != completeObservedAtMS {
		t.Fatalf("cross-scope logical window scope=%q last_seen_at_ms=%d", inventoryScopeKey, lastSeenAtMS)
	}
}

func TestQuotaLifecycleCrossScopePartialCannotReactivateInactiveWindow(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	ownerScope := "codex:rate-limits"
	write := func(entry WriteEntry) {
		t.Helper()
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
			t.Fatalf("write lifecycle observation: %v", err)
		}
	}
	write(quotaLifecycleWriteEntryWithObservation(
		"complete", "inspection", "owner-present", ownerScope,
		quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{weekly},
	))
	write(quotaLifecycleWriteEntryWithObservation(
		"complete", "inspection", "owner-missing-first", ownerScope,
		quotaLifecycleBaseMS+2*quotaLifecycleHourMS, nil,
	))
	write(quotaLifecycleWriteEntryWithObservation(
		"complete", "inspection", "owner-missing-confirmed", ownerScope,
		quotaLifecycleBaseMS+3*quotaLifecycleHourMS, nil,
	))

	foreign := quotaLifecycleFixedWindow(
		"weekly", "weekly", quotaLifecycleBaseMS+quotaLifecycleDayMS, 7*24*60*60, 80,
	)
	foreign.Source = "response_header"
	write(quotaLifecycleWriteEntryWithObservation(
		"partial", "response_header", "foreign-reopen", "codex:legacy-header",
		quotaLifecycleBaseMS+4*quotaLifecycleHourMS, []WindowInput{foreign},
	))

	window := queryQuotaLifecycleWindows(t, service, true)["weekly"]
	if window.Availability != "inactive" || window.ActivationGeneration != 1 ||
		window.DeactivatedAtMS == nil ||
		*window.DeactivatedAtMS != quotaLifecycleBaseMS+2*quotaLifecycleHourMS ||
		window.UsedPercent == nil || *window.UsedPercent != 20 {
		t.Fatalf("cross-scope partial reactivated inactive lifecycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open inactive cross-scope database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var activeActivations, activeCycles int
	if err := db.QueryRow(`select count(*) from account_quota_window_activations
		where deactivated_at_ms is null`).Scan(&activeActivations); err != nil {
		t.Fatalf("count active activations: %v", err)
	}
	if err := db.QueryRow(`select count(*) from account_quota_cycles
		where actual_end_ms is null`).Scan(&activeCycles); err != nil {
		t.Fatalf("count active cycles: %v", err)
	}
	if activeActivations != 0 || activeCycles != 0 {
		t.Fatalf("cross-scope partial created active lifecycle: activations=%d cycles=%d", activeActivations, activeCycles)
	}
}

func TestQuotaLifecycleCrossScopeRemovalCannotDeactivateOwnerWindow(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "inspection", "owner-present", "codex:rate-limits",
			quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{weekly},
		),
	}}); err != nil {
		t.Fatalf("write owner lifecycle observation: %v", err)
	}

	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{{
		RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Observation: &ObservationInput{
			Source: "response_header", SourceObservationID: "foreign-removal",
			ObservedAtMS:      quotaLifecycleBaseMS + 2*quotaLifecycleHourMS,
			InventoryScopeKey: "codex:legacy-header", InventoryMode: "delta",
		},
		Windows: []WindowInput{},
		RemovedWindows: []RemovedWindowInput{{
			ProviderWindowID: "weekly", ModelScopeKind: "all",
		}},
	}}}); err != nil {
		t.Fatalf("write cross-scope removal: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.Availability != "active" || window.ActivationGeneration != 1 ||
		window.DeactivatedAtMS != nil || window.CurrentCycle == nil ||
		window.CurrentCycle.ActualEndMS != nil {
		t.Fatalf("cross-scope removal deactivated owner lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleRepeatedDeltaRemovalPreservesOriginalDeactivationTime(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+quotaLifecycleHourMS,
		[]WindowInput{weekly},
	)

	remove := func(observationID string, observedAtMS int64) {
		entry := quotaLifecycleWriteEntryWithObservation(
			"delta",
			"inspection",
			observationID,
			"codex:quota-windows",
			observedAtMS,
			nil,
		)
		entry.RemovedWindows = []RemovedWindowInput{{
			ProviderWindowID: "weekly",
			ModelScopeKind:   "all",
		}}
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
			t.Fatalf("write delta removal %q: %v", observationID, err)
		}
	}

	firstRemovedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	remove("first-removal", firstRemovedAtMS)
	remove("repeated-removal", quotaLifecycleBaseMS+3*quotaLifecycleHourMS)

	window := queryQuotaLifecycleWindows(t, service, true)["weekly"]
	if window.Availability != "inactive" || window.DeactivatedAtMS == nil ||
		*window.DeactivatedAtMS != firstRemovedAtMS || window.ActivationGeneration != 1 {
		t.Fatalf("repeated delta removal lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleIgnoresOutOfOrderCompleteOmissions(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 10)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 20)
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"
	currentObservedAtMS := quotaLifecycleBaseMS + 6*quotaLifecycleHourMS
	writeQuotaLifecycleObservation(t, service, "complete", currentObservedAtMS, []WindowInput{fiveHour, weekly})

	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+2*quotaLifecycleHourMS, []WindowInput{weekly})
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+3*quotaLifecycleHourMS, []WindowInput{weekly})

	windows := queryQuotaLifecycleWindows(t, service, false)
	if windows["five-hour"].Availability != "active" ||
		windows["five-hour"].LastSeenAtMS != currentObservedAtMS ||
		windows["five-hour"].ActivationGeneration != 1 {
		t.Fatalf("old complete observations changed five-hour lifecycle = %#v", windows["five-hour"])
	}
}

func TestQuotaLifecycleClosesFixedCycleWhenProviderChangesWindowMode(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 40)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{weekly})

	durationSeconds := int64(7 * 24 * 60 * 60)
	usedPercent := 45.0
	modeChangedAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	rolling := WindowInput{
		ProviderWindowID: "weekly",
		WindowKind:       "weekly",
		WindowMode:       "rolling",
		ModelScopeKind:   "all",
		Source:           "inspection",
		BoundaryAccuracy: "estimated",
		DurationSeconds:  &durationSeconds,
		UsedPercent:      &usedPercent,
	}
	writeQuotaLifecycleObservation(t, service, "complete", modeChangedAtMS, []WindowInput{rolling})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.WindowMode != "rolling" || window.CurrentCycle != nil || window.UsedPercent == nil ||
		*window.UsedPercent != usedPercent {
		t.Fatalf("rolling mode lifecycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open mode-change test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var state, endReason string
	var actualEndMS int64
	if err := db.QueryRow(`select state, actual_end_ms, end_reason
		from account_quota_cycles order by id desc limit 1`).Scan(&state, &actualEndMS, &endReason); err != nil {
		t.Fatalf("read mode-changed quota cycle: %v", err)
	}
	if state != "closed" || actualEndMS != modeChangedAtMS || endReason != "mode_changed" {
		t.Fatalf("mode-changed cycle state=%q actual_end_ms=%d end_reason=%q", state, actualEndMS, endReason)
	}

	reopenedStartMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	reopened := quotaLifecycleFixedWindow("weekly", "weekly", reopenedStartMS, 7*24*60*60, 1)
	writeQuotaLifecycleObservation(t, service, "complete", reopenedStartMS+1_000, []WindowInput{reopened})
	window = queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.WindowMode != "fixed" || window.CurrentCycle == nil ||
		window.PreviousCycle != nil {
		t.Fatalf("reopened fixed lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleDoesNotCrossModeChangeWhenFindingHistoricalPrevious(t *testing.T) {
	const durationSeconds = int64(24 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	secondStartMS := firstEndMS + 8*60*1000
	thirdStartMS := secondStartMS + 3*quotaLifecycleHourMS
	service := newQuotaSnapshotTestService(t, thirdStartMS+quotaLifecycleHourMS)

	first := quotaLifecycleFixedWindow("weekly", "weekly", firstStartMS, durationSeconds, 70)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})
	second := quotaLifecycleFixedWindow("weekly", "weekly", secondStartMS, durationSeconds, 50)
	writeQuotaLifecycleObservation(t, service, "complete", secondStartMS+quotaLifecycleHourMS, []WindowInput{second})

	duration := durationSeconds
	used := 45.0
	rolling := WindowInput{
		ProviderWindowID: "weekly",
		WindowKind:       "weekly",
		WindowMode:       "rolling",
		ModelScopeKind:   "all",
		Source:           "inspection",
		BoundaryAccuracy: "estimated",
		DurationSeconds:  &duration,
		UsedPercent:      &used,
	}
	writeQuotaLifecycleObservation(t, service, "complete", secondStartMS+2*quotaLifecycleHourMS, []WindowInput{rolling})

	third := quotaLifecycleFixedWindow("weekly", "weekly", thirdStartMS, durationSeconds, 1)
	writeQuotaLifecycleObservation(t, service, "complete", thirdStartMS+1_000, []WindowInput{third})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != thirdStartMS || window.PreviousCycle != nil {
		t.Fatalf("mode-change barrier leaked historical previous = %#v", window)
	}
}

func TestQuotaLifecycleRestoresClosedProviderCycleWithoutDuplicateInsert(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	original := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 40)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{original})
	initial := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if initial.CurrentCycle == nil {
		t.Fatalf("initial fixed lifecycle = %#v", initial)
	}
	initialCycleID := initial.CurrentCycle.ID

	durationSeconds := int64(7 * 24 * 60 * 60)
	usedPercent := 45.0
	rolling := WindowInput{
		ProviderWindowID: "weekly",
		WindowKind:       "weekly",
		WindowMode:       "rolling",
		ModelScopeKind:   "all",
		Source:           "inspection",
		BoundaryAccuracy: "estimated",
		DurationSeconds:  &durationSeconds,
		UsedPercent:      &usedPercent,
	}
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+2*quotaLifecycleHourMS, []WindowInput{rolling})
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+3*quotaLifecycleHourMS, []WindowInput{original})

	restored := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if restored.CurrentCycle == nil || restored.CurrentCycle.ID != initialCycleID ||
		restored.CurrentCycle.ActualEndMS != nil || restored.PreviousCycle != nil {
		t.Fatalf("restored provider cycle = %#v", restored)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open restored-cycle database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count restored cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("restored cycle count = %d, want 1", cycleCount)
	}
}

func TestQuotaLifecycleExactEvidenceReplacesDerivedCycleBoundary(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	durationSeconds := int64(7 * 24 * 60 * 60)
	derivedStartMS := quotaLifecycleBaseMS
	derivedEndMS := derivedStartMS + durationSeconds*1000
	exactStartMS := derivedStartMS + 2*60*1000
	exactEndMS := derivedEndMS + 2*60*1000
	derivedUsedPercent := 4.0
	exactUsedPercent := 0.0

	derived := WindowInput{
		ProviderWindowID: "weekly", WindowKind: "weekly", WindowMode: "fixed",
		ModelScopeKind: "all", Source: "response_header", BoundaryAccuracy: "derived",
		CycleStartMS: &derivedStartMS, CycleEndMS: &derivedEndMS,
		DurationSeconds: &durationSeconds, UsedPercent: &derivedUsedPercent,
	}
	writeQuotaLifecycleObservation(t, service, "partial", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{derived})

	exact := derived
	exact.Source = "inspection"
	exact.BoundaryAccuracy = "exact"
	exact.CycleStartMS = &exactStartMS
	exact.CycleEndMS = &exactEndMS
	exact.UsedPercent = &exactUsedPercent
	writeQuotaLifecycleObservation(t, service, "partial", quotaLifecycleBaseMS+2*quotaLifecycleHourMS, []WindowInput{exact})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != exactStartMS ||
		window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != exactStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != exactEndMS ||
		window.CurrentCycle.BoundaryAccuracy != "exact" || window.CycleStartMS == nil ||
		*window.CycleStartMS != exactStartMS || window.CycleEndMS == nil || *window.CycleEndMS != exactEndMS {
		t.Fatalf("exact cycle boundary = %#v", window)
	}
	if window.PreviousCycle != nil {
		t.Fatalf("precision upgrade created previous cycle = %#v", window.PreviousCycle)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open precision-upgrade database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count precision-upgrade cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("precision-upgrade cycle count = %d, want 1", cycleCount)
	}
}

func TestQuotaLifecycleExposesSameActivationHistoricalCycleAsPreviousAfterGap(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+4*quotaLifecycleDayMS)
	first := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 24*60*60, 70)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{first})

	firstEndMS := quotaLifecycleBaseMS + 24*60*60*1000
	secondStartMS := firstEndMS + 477*1000
	second := quotaLifecycleFixedWindow("weekly", "weekly", secondStartMS, 24*60*60, 10)
	writeQuotaLifecycleObservation(t, service, "complete", secondStartMS+quotaLifecycleHourMS, []WindowInput{second})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != secondStartMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ActualStartMS != quotaLifecycleBaseMS ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != firstEndMS ||
		window.PreviousCycle.EndReason != "scheduled" ||
		window.PreviousCycle.ActivationID != window.CurrentCycle.ActivationID {
		t.Fatalf("scheduled gap previous lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleDoesNotReexposeCollapsedFragmentAsPrevious(t *testing.T) {
	const durationSeconds = int64(24 * 60 * 60)
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+3*quotaLifecycleDayMS)
	initial := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, durationSeconds, 70)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{initial})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open collapsed-fragment database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var activationID, originalCycleID, originalSnapshotID int64
	if err := db.QueryRow(`select activation_id, logical_window_id, cycle_id, id
		from account_quota_snapshots order by id limit 1`).Scan(
		&activationID, new(int64), &originalCycleID, &originalSnapshotID,
	); err != nil {
		t.Fatalf("read initial collapsed-fragment lifecycle: %v", err)
	}

	firstEndMS := quotaLifecycleBaseMS + durationSeconds*1000
	fragmentStartMS := firstEndMS + 5*quotaLifecycleHourMS
	currentStartMS := fragmentStartMS + 30*1000
	invalidEndMS := fragmentStartMS + 2*60*1000
	if _, err := db.Exec(`update account_quota_cycles set
		state = 'closed', actual_end_ms = ?, end_reason = 'scheduled' where id = ?`,
		firstEndMS, originalCycleID); err != nil {
		t.Fatalf("close initial collapsed-fragment cycle: %v", err)
	}

	insertCycle := func(key, state string, startMS int64, endMS *int64, endReason string) int64 {
		t.Helper()
		result, insertErr := db.Exec(`insert into account_quota_cycles (
			activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
			actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
			created_at_ms, updated_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, 'exact', ?, ?, ?)`,
			activationID, key, state, startMS, startMS+durationSeconds*1000,
			startMS, endMS, durationSeconds, endReason, startMS, startMS,
		)
		if insertErr != nil {
			t.Fatalf("insert collapsed-fragment cycle %s: %v", key, insertErr)
		}
		id, insertErr := result.LastInsertId()
		if insertErr != nil {
			t.Fatalf("read collapsed-fragment cycle %s ID: %v", key, insertErr)
		}
		return id
	}
	fragmentEnd := currentStartMS
	fragmentCycleID := insertCycle("weekly:fragment", "closed", fragmentStartMS, &fragmentEnd, "early_reset")
	currentCycleID := insertCycle("weekly:current", "active", currentStartMS, nil, "")
	_ = insertCycle("weekly:overlap", "closed", fragmentStartMS-2*quotaLifecycleHourMS, &invalidEndMS, "scheduled")

	insertSnapshot := func(cycleID int64, sourceID string, observedAtMS, startMS int64, usedPercent float64) {
		t.Helper()
		_, insertErr := db.Exec(`insert into account_quota_snapshots (
			observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			model_ids_json, scope_fingerprint, content_hash, source, source_observation_id,
			observed_at_ms, boundary_accuracy, cycle_start_ms, cycle_end_ms,
			duration_seconds, used_percent, created_at_ms
		) select observation_id, logical_window_id, activation_id, ?, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			model_ids_json, scope_fingerprint, ?, 'inspection', ?, ?, 'exact', ?, ?, ?, ?, ?
			from account_quota_snapshots where id = ?`,
			cycleID, sourceID, sourceID, observedAtMS,
			startMS, startMS+durationSeconds*1000, durationSeconds, usedPercent, observedAtMS,
			originalSnapshotID,
		)
		if insertErr != nil {
			t.Fatalf("insert collapsed-fragment snapshot %s: %v", sourceID, insertErr)
		}
	}
	insertSnapshot(fragmentCycleID, "fragment-observation", fragmentStartMS+1_000, fragmentStartMS, 40)
	insertSnapshot(currentCycleID, "current-observation", currentStartMS+1_000, currentStartMS, 38)

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != fragmentCycleID ||
		window.PreviousCycle == nil || window.PreviousCycle.ID != originalCycleID ||
		window.PreviousCycle.ID == fragmentCycleID || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != firstEndMS {
		t.Fatalf("collapsed fragment previous lifecycle = %#v", window)
	}
}

func TestQuotaLifecyclePartialFiveHourInfersAndPreservesWeeklyRelationship(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 10)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{weekly})

	fiveHourStartMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", fiveHourStartMS, 5*60*60, 20)
	writeQuotaLifecycleObservation(t, service, "partial", fiveHourStartMS+1_000, []WindowInput{fiveHour})
	initial := queryQuotaLifecycleWindows(t, service, false)
	if initial["five-hour"].RelationshipKind != "concurrent_subwindow" ||
		initial["five-hour"].ContainerWindowID != "weekly" ||
		initial["five-hour"].CurrentCycle == nil || initial["weekly"].CurrentCycle == nil ||
		initial["five-hour"].CurrentCycle.ParentCycleID == nil ||
		*initial["five-hour"].CurrentCycle.ParentCycleID != initial["weekly"].CurrentCycle.ID {
		t.Fatalf("inferred five-hour relationship: five-hour=%#v weekly=%#v", initial["five-hour"], initial["weekly"])
	}

	unknownUsedPercent := 30.0
	unknown := WindowInput{
		ProviderWindowID: "five-hour",
		WindowKind:       "unknown",
		WindowMode:       "unknown",
		ModelScopeKind:   "all",
		Source:           "response_header",
		BoundaryAccuracy: "unknown",
		UsedPercent:      &unknownUsedPercent,
	}
	writeQuotaLifecycleObservation(t, service, "partial", fiveHourStartMS+2_000, []WindowInput{unknown})
	preserved := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if preserved.WindowKind != "five_hour" || preserved.WindowMode != "fixed" ||
		preserved.RelationshipKind != "concurrent_subwindow" || preserved.ContainerWindowID != "weekly" ||
		preserved.CurrentCycle == nil || preserved.UsedPercent == nil || *preserved.UsedPercent != unknownUsedPercent {
		t.Fatalf("partial unknown five-hour lifecycle = %#v", preserved)
	}
}

func TestQuotaLifecyclePartialSupplementalFiveHourInfersExistingFamilyContainer(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("code-review-weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 10)
	writeQuotaLifecycleObservation(t, service, "partial", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{weekly})

	fiveHourStartMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	fiveHour := quotaLifecycleFixedWindow("code-review-five-hour", "five_hour", fiveHourStartMS, 5*60*60, 20)
	writeQuotaLifecycleObservation(t, service, "partial", fiveHourStartMS+1_000, []WindowInput{fiveHour})

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
	})
	if err != nil {
		t.Fatalf("query supplemental family inference: %v", err)
	}
	byID := make(map[string]Window, len(result.Items[0].Windows))
	for _, window := range result.Items[0].Windows {
		byID[window.ProviderWindowID] = window
	}
	child := byID["code-review-five-hour"]
	parent := byID["code-review-weekly"]
	if child.RelationshipKind != "concurrent_subwindow" || child.ContainerWindowID != "code-review-weekly" ||
		child.CurrentCycle == nil || parent.CurrentCycle == nil || child.CurrentCycle.ParentCycleID == nil ||
		*child.CurrentCycle.ParentCycleID != parent.CurrentCycle.ID {
		t.Fatalf("supplemental family inference: child=%#v parent=%#v", child, parent)
	}
}

func TestQuotaLifecycleLinksConcurrentCyclesWithinMatchingModelScope(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	makeScoped := func(kind, scopeKey string, startMS, durationSeconds int64) WindowInput {
		window := quotaLifecycleFixedWindow(
			map[string]string{"five_hour": "five-hour", "weekly": "weekly"}[kind],
			kind,
			startMS,
			durationSeconds,
			20,
		)
		window.ModelScopeKind = "family"
		window.ModelScopeKey = scopeKey
		if kind == "five_hour" {
			window.RelationshipKind = "concurrent_subwindow"
			window.ContainerWindowID = "weekly"
		}
		return window
	}
	windows := []WindowInput{
		makeScoped("five_hour", "gemini", quotaLifecycleBaseMS, 5*60*60),
		makeScoped("weekly", "gemini", quotaLifecycleBaseMS, 7*24*60*60),
		makeScoped("five_hour", "claude_gpt", quotaLifecycleBaseMS, 5*60*60),
		makeScoped("weekly", "claude_gpt", quotaLifecycleBaseMS, 7*24*60*60),
	}
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, windows)

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
	})
	if err != nil {
		t.Fatalf("query scoped parent cycles: %v", err)
	}
	byScopeAndKind := make(map[string]Window)
	for _, window := range result.Items[0].Windows {
		byScopeAndKind[window.ModelScopeKey+"\x00"+window.WindowKind] = window
	}
	for _, scopeKey := range []string{"gemini", "claude_gpt"} {
		fiveHour := byScopeAndKind[scopeKey+"\x00five_hour"]
		weekly := byScopeAndKind[scopeKey+"\x00weekly"]
		if fiveHour.CurrentCycle == nil || weekly.CurrentCycle == nil ||
			fiveHour.CurrentCycle.ParentCycleID == nil ||
			*fiveHour.CurrentCycle.ParentCycleID != weekly.CurrentCycle.ID {
			t.Fatalf("scoped cycle relationship %s: five-hour=%#v weekly=%#v", scopeKey, fiveHour, weekly)
		}
	}
}

func TestQuotaLifecycleLinksEachCodexQuotaFamilyWithinSharedScope(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	windows := []WindowInput{
		quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 10),
		quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20),
		quotaLifecycleFixedWindow("code-review-five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 30),
		quotaLifecycleFixedWindow("code-review-weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 40),
		quotaLifecycleFixedWindow("credits-five-hour-0", "five_hour", quotaLifecycleBaseMS, 5*60*60, 50),
		quotaLifecycleFixedWindow("credits-weekly-0", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 60),
	}
	applyCodexWindowRelationships(windows)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, windows)

	result, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
	})
	if err != nil {
		t.Fatalf("query quota family relationships: %v", err)
	}
	byID := make(map[string]Window, len(result.Items[0].Windows))
	for _, window := range result.Items[0].Windows {
		byID[window.ProviderWindowID] = window
	}
	for childID, parentID := range map[string]string{
		"five-hour":             "weekly",
		"code-review-five-hour": "code-review-weekly",
		"credits-five-hour-0":   "credits-weekly-0",
	} {
		child := byID[childID]
		parent := byID[parentID]
		if child.RelationshipKind != "concurrent_subwindow" || child.ContainerWindowID != parentID ||
			child.CurrentCycle == nil || parent.CurrentCycle == nil || child.CurrentCycle.ParentCycleID == nil ||
			*child.CurrentCycle.ParentCycleID != parent.CurrentCycle.ID {
			t.Fatalf("quota family relationship %s -> %s: child=%#v parent=%#v", childID, parentID, child, parent)
		}
	}
}

func TestQuotaLifecycleDoesNotLinkConcurrentCyclesAcrossModelScopes(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 20)
	fiveHour.ModelScopeKind = "family"
	fiveHour.ModelScopeKey = "gemini"
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	weekly.ModelScopeKind = "family"
	weekly.ModelScopeKey = "claude_gpt"

	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+quotaLifecycleHourMS,
		[]WindowInput{fiveHour, weekly},
	)

	windows := queryQuotaLifecycleWindows(t, service, false)
	if windows["five-hour"].CurrentCycle == nil ||
		windows["five-hour"].CurrentCycle.ParentCycleID != nil {
		t.Fatalf("mismatched scoped cycles were linked: %#v", windows)
	}
}

func TestQuotaLifecycleDoesNotLinkConcurrentCyclesAcrossInventoryScopes(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 20)
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"

	for _, entry := range []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "inspection", "weekly-owner", "codex:weekly-owner",
			quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{weekly},
		),
		quotaLifecycleWriteEntryWithObservation(
			"complete", "inspection", "five-hour-owner", "codex:five-hour-owner",
			quotaLifecycleBaseMS+2*quotaLifecycleHourMS, []WindowInput{fiveHour},
		),
	} {
		if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry}}); err != nil {
			t.Fatalf("write cross-inventory relationship observation: %v", err)
		}
	}

	windows := queryQuotaLifecycleWindows(t, service, false)
	if windows["five-hour"].CurrentCycle == nil ||
		windows["five-hour"].CurrentCycle.ParentCycleID != nil {
		t.Fatalf("cross-inventory cycles were linked: %#v", windows)
	}
}

func TestQuotaLifecycleResetsWeeklyWithoutSplittingFiveHour(t *testing.T) {
	resetAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleDayMS
	service := newQuotaSnapshotTestService(t, resetAtMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 40)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", resetAtMS-2*quotaLifecycleHourMS, 5*60*60, 25)
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS-quotaLifecycleHourMS, []WindowInput{fiveHour, weekly})

	resetWeekly := quotaLifecycleFixedWindow("weekly", "weekly", resetAtMS, 7*24*60*60, 1)
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS+1_000, []WindowInput{fiveHour, resetWeekly})

	windows := queryQuotaLifecycleWindows(t, service, false)
	weeklyState := windows["weekly"]
	if weeklyState.PreviousCycle == nil || weeklyState.PreviousCycle.ActualEndMS == nil ||
		*weeklyState.PreviousCycle.ActualEndMS != resetAtMS || weeklyState.PreviousCycle.EndReason != "early_reset" ||
		weeklyState.PreviousCycle.ForecastEligible {
		t.Fatalf("weekly early reset = %#v", weeklyState)
	}
	fiveHourState := windows["five-hour"]
	if fiveHourState.CurrentCycle == nil || fiveHourState.PreviousCycle != nil ||
		weeklyState.PreviousCycle == nil || fiveHourState.CurrentCycle.ParentCycleID == nil ||
		*fiveHourState.CurrentCycle.ParentCycleID != weeklyState.PreviousCycle.ID {
		t.Fatalf("weekly-only reset split five-hour cycle: %#v", fiveHourState)
	}
}

func TestQuotaLifecycleUsesFirstObservedRequestForEarlyResetBoundary(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	firstRequestAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleDayMS
	providerStartMS := firstRequestAtMS + 30_000
	service := newQuotaSnapshotTestService(t, firstRequestAtMS+quotaLifecycleDayMS)
	oldCycle := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, durationSeconds, 4)
	writeQuotaLifecycleObservation(t, service, "complete", firstRequestAtMS-quotaLifecycleHourMS, []WindowInput{oldCycle})

	reset := quotaLifecycleFixedWindow("weekly", "weekly", providerStartMS, durationSeconds, 0)
	reset.Source = "response_header"
	writeQuotaLifecycleObservation(t, service, "partial", firstRequestAtMS, []WindowInput{reset})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != firstRequestAtMS ||
		window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != providerStartMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != firstRequestAtMS || window.PreviousCycle.EndReason != "early_reset" {
		t.Fatalf("early reset request boundary = %#v", window)
	}
}

func TestQuotaLifecycleNormalizesStoredEarlyResetBoundaryToFirstConfirmedObservation(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	firstRequestAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleDayMS
	providerStartMS := firstRequestAtMS + 30_000
	service, path := newQuotaSnapshotTestServiceWithPath(t, firstRequestAtMS+quotaLifecycleDayMS)
	oldCycle := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, durationSeconds, 40)
	writeQuotaLifecycleObservation(t, service, "complete", firstRequestAtMS-quotaLifecycleHourMS, []WindowInput{oldCycle})

	reset := quotaLifecycleFixedWindow("weekly", "weekly", providerStartMS, durationSeconds, 1)
	writeQuotaLifecycleObservation(t, service, "complete", firstRequestAtMS, []WindowInput{reset})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open lifecycle database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`update account_quota_cycles set actual_end_ms = ?
		where end_reason = 'early_reset'`, providerStartMS); err != nil {
		t.Fatalf("restore legacy previous boundary: %v", err)
	}
	if _, err := db.Exec(`update account_quota_cycles set actual_start_ms = ?
		where actual_end_ms is null`, providerStartMS); err != nil {
		t.Fatalf("restore legacy current boundary: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != firstRequestAtMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != firstRequestAtMS {
		t.Fatalf("normalized stored early reset boundary = %#v", window)
	}
}

func TestQuotaLifecycleDoesNotCollapseEarlyResetFragmentAcrossObservationGap(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	firstRequestAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleDayMS
	providerStartMS := firstRequestAtMS + 30*1000
	currentStartMS := providerStartMS + 2*60*1000
	service, path := newQuotaSnapshotTestServiceWithPath(t, currentStartMS+quotaLifecycleDayMS)
	oldCycle := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, durationSeconds, 40)
	writeQuotaLifecycleObservation(t, service, "complete", firstRequestAtMS-quotaLifecycleHourMS, []WindowInput{oldCycle})

	reset := quotaLifecycleFixedWindow("weekly", "weekly", providerStartMS, durationSeconds, 1)
	writeQuotaLifecycleObservation(t, service, "complete", firstRequestAtMS, []WindowInput{reset})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open lifecycle database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var oldCycleID, currentCycleID int64
	if err := db.QueryRow(`select id from account_quota_cycles
		where end_reason = 'early_reset' limit 1`).Scan(&oldCycleID); err != nil {
		t.Fatalf("read early-reset fragment cycle: %v", err)
	}
	if err := db.QueryRow(`select id from account_quota_cycles
		where actual_end_ms is null limit 1`).Scan(&currentCycleID); err != nil {
		t.Fatalf("read active cycle: %v", err)
	}
	if _, err := db.Exec(`update account_quota_cycles set actual_end_ms = ? where id = ?`, providerStartMS, oldCycleID); err != nil {
		t.Fatalf("restore early-reset fragment end: %v", err)
	}
	if _, err := db.Exec(`update account_quota_cycles set actual_start_ms = ? where id = ?`, currentStartMS, currentCycleID); err != nil {
		t.Fatalf("introduce early-reset observation gap: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != currentCycleID ||
		window.CurrentCycle.ActualStartMS != currentStartMS || window.PreviousCycle == nil ||
		window.PreviousCycle.ID != oldCycleID || window.PreviousCycle.EndReason != "early_reset" ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != providerStartMS {
		t.Fatalf("early-reset gap lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleMarksConcurrentFiveHourAndWeeklyResetAsProviderReset(t *testing.T) {
	resetAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleDayMS
	service := newQuotaSnapshotTestService(t, resetAtMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 40)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", resetAtMS-2*quotaLifecycleHourMS, 5*60*60, 25)
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS-quotaLifecycleHourMS, []WindowInput{fiveHour, weekly})

	resetWeekly := quotaLifecycleFixedWindow("weekly", "weekly", resetAtMS, 7*24*60*60, 1)
	resetFiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", resetAtMS, 5*60*60, 2)
	resetFiveHour.RelationshipKind = "concurrent_subwindow"
	resetFiveHour.ContainerWindowID = "weekly"
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS+1_000, []WindowInput{resetFiveHour, resetWeekly})

	windows := queryQuotaLifecycleWindows(t, service, false)
	for _, id := range []string{"five-hour", "weekly"} {
		window := windows[id]
		if window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
			*window.PreviousCycle.ActualEndMS != resetAtMS || window.PreviousCycle.EndReason != "provider_reset" ||
			window.PreviousCycle.ForecastEligible {
			t.Fatalf("%s provider reset = %#v", id, window)
		}
	}
	fiveHourState := windows["five-hour"]
	weeklyState := windows["weekly"]
	if fiveHourState.RelationshipKind != "concurrent_subwindow" || fiveHourState.ContainerWindowID != "weekly" {
		t.Fatalf("five-hour relationship = %#v", fiveHourState)
	}
	if fiveHourState.CurrentCycle == nil || weeklyState.CurrentCycle == nil ||
		fiveHourState.CurrentCycle.ParentCycleID == nil ||
		*fiveHourState.CurrentCycle.ParentCycleID != weeklyState.CurrentCycle.ID {
		t.Fatalf("five-hour parent cycle was not linked: five-hour=%#v weekly=%#v", fiveHourState, weeklyState)
	}
}

func TestQuotaLifecycleDetectsProviderResetWhenBoundariesDoNotChange(t *testing.T) {
	resetAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 65)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 75)
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS-quotaLifecycleHourMS, []WindowInput{fiveHour, weekly})

	resetWeekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 1)
	resetFiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 1)
	resetFiveHour.RelationshipKind = "concurrent_subwindow"
	resetFiveHour.ContainerWindowID = "weekly"
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS, []WindowInput{resetFiveHour, resetWeekly})

	windows := queryQuotaLifecycleWindows(t, service, false)
	for _, id := range []string{"five-hour", "weekly"} {
		window := windows[id]
		if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != resetAtMS ||
			window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
			*window.PreviousCycle.ActualEndMS != resetAtMS || window.PreviousCycle.EndReason != "provider_reset" ||
			window.PreviousCycle.ForecastEligible {
			t.Fatalf("same-boundary provider reset %s = %#v", id, window)
		}
	}
	if windows["five-hour"].CurrentCycle.ParentCycleID == nil ||
		*windows["five-hour"].CurrentCycle.ParentCycleID != windows["weekly"].CurrentCycle.ID {
		t.Fatalf("same-boundary reset parent cycles = %#v", windows)
	}
}

func TestQuotaLifecycleDetectsCounterResetAcrossObservationSources(t *testing.T) {
	resetAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	beforeReset := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 65)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete",
			"api_query",
			"api-before-reset",
			"codex:rate-limits",
			resetAtMS-quotaLifecycleHourMS,
			[]WindowInput{beforeReset},
		),
	}}); err != nil {
		t.Fatalf("write API quota before reset: %v", err)
	}

	afterReset := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 1)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"partial",
			"response_header",
			"header-after-reset",
			"codex:rate-limits",
			resetAtMS,
			[]WindowInput{afterReset},
		),
	}}); err != nil {
		t.Fatalf("write Header quota after reset: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != resetAtMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != resetAtMS ||
		window.PreviousCycle.EndReason != "early_reset" || window.PreviousCycle.ForecastEligible {
		t.Fatalf("cross-source counter reset lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleDoesNotSplitCycleForSmallQuotaCorrection(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	first := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 40)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{first})

	corrected := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 38)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+2*quotaLifecycleHourMS, []WindowInput{corrected})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS ||
		window.PreviousCycle != nil {
		t.Fatalf("small quota correction split lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleDetectsLargeQuotaDropReset(t *testing.T) {
	resetAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	service := newQuotaSnapshotTestService(t, resetAtMS+quotaLifecycleDayMS)
	first := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 60)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{first})

	reset := quotaLifecycleFixedWindow("weekly", "weekly", resetAtMS, 7*24*60*60, 25)
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS+1_000, []WindowInput{reset})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != resetAtMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != resetAtMS || window.PreviousCycle.EndReason != "early_reset" ||
		window.PreviousCycle.ForecastEligible {
		t.Fatalf("large quota drop reset lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleDoesNotSplitLowUsageCycleWithoutBoundaryShift(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	first := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 4)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{first})

	nearZero := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 0)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+2*quotaLifecycleHourMS, []WindowInput{nearZero})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS ||
		window.PreviousCycle != nil {
		t.Fatalf("same-boundary low usage split lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleDetectsCalendarCounterReset(t *testing.T) {
	resetAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	beforeReset := quotaLifecycleFixedWindow("calendar-week", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 65)
	beforeReset.WindowMode = "calendar"
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		resetAtMS-quotaLifecycleHourMS,
		[]WindowInput{beforeReset},
	)

	afterReset := quotaLifecycleFixedWindow("calendar-week", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 1)
	afterReset.WindowMode = "calendar"
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS, []WindowInput{afterReset})

	window := queryQuotaLifecycleWindows(t, service, false)["calendar-week"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != resetAtMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != resetAtMS ||
		window.PreviousCycle.EndReason != "early_reset" || window.PreviousCycle.ForecastEligible {
		t.Fatalf("calendar counter reset lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleActivatesCodexCycleFromConfirmedCallAfterProvisionalAPI(t *testing.T) {
	location := time.FixedZone("UTC+8", 8*60*60)
	at := func(day, hour, minute int) int64 {
		return time.Date(2026, time.August, day, hour, minute, 0, 0, location).UnixMilli()
	}
	const durationSeconds = int64(7 * 24 * 60 * 60)
	oldStartMS := at(9, 8, 28)
	oldEndMS := at(16, 8, 28)
	provisionalAtMS := at(11, 9, 24)
	confirmedAtMS := at(11, 9, 27)
	confirmedStartMS := at(11, 8, 0)
	confirmedEndMS := confirmedStartMS + durationSeconds*1000
	driftAtMS := at(11, 9, 30)
	service, path := newQuotaSnapshotTestServiceWithPath(t, at(12, 8, 0))

	oldCycle := quotaLifecycleFixedWindow("weekly", "weekly", oldStartMS, durationSeconds, 65)
	writeQuotaLifecycleObservation(t, service, "complete", at(10, 8, 30), []WindowInput{oldCycle})

	provisional := quotaLifecycleFixedWindow("weekly", "weekly", provisionalAtMS, durationSeconds, 0)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-provisional", "codex:quota-windows",
			provisionalAtMS, []WindowInput{provisional},
		),
	}}); err != nil {
		t.Fatalf("write provisional API boundary: %v", err)
	}

	beforeCall := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if beforeCall.CurrentCycle != nil || beforeCall.PreviousCycle == nil ||
		beforeCall.PreviousCycle.ActualStartMS != oldStartMS || beforeCall.PreviousCycle.EndReason != "early_reset" ||
		beforeCall.PreviousCycle.ActualEndMS == nil || *beforeCall.PreviousCycle.ActualEndMS != provisionalAtMS {
		t.Fatalf("provisional API boundary should close the old cycle without opening a successor: %#v", beforeCall)
	}

	confirmed := quotaLifecycleFixedWindow("weekly", "weekly", confirmedStartMS, durationSeconds, 0)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"partial", "response_header", "header-first-call", "codex:quota-windows",
			confirmedAtMS, []WindowInput{confirmed},
		),
	}}); err != nil {
		t.Fatalf("write confirmed Header boundary: %v", err)
	}

	drift := quotaLifecycleFixedWindow("weekly", "weekly", driftAtMS, durationSeconds, 0)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-after-confirmation", "codex:quota-windows",
			driftAtMS, []WindowInput{drift},
		),
	}}); err != nil {
		t.Fatalf("write API drift after confirmation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != confirmedStartMS ||
		window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != confirmedStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != confirmedEndMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ScheduledStartMS == nil ||
		*window.PreviousCycle.ScheduledStartMS != oldStartMS || window.PreviousCycle.ScheduledEndMS == nil ||
		*window.PreviousCycle.ScheduledEndMS != oldEndMS || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != confirmedStartMS {
		t.Fatalf("confirmed Codex lifecycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open lifecycle database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount, unassignedProvisionalCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count confirmed lifecycle cycles: %v", err)
	}
	if err := db.QueryRow(`select count(*) from account_quota_snapshots
		where source = 'api_query' and source_observation_id in ('api-provisional', 'api-after-confirmation')
			and cycle_id is null and boundary_accuracy = 'unknown'`).Scan(&unassignedProvisionalCount); err != nil {
		t.Fatalf("count unassigned provisional snapshots: %v", err)
	}
	if cycleCount != 2 || unassignedProvisionalCount != 2 {
		t.Fatalf("cycle_count=%d unassigned_provisional_count=%d, want 2 and 2", cycleCount, unassignedProvisionalCount)
	}
}

func TestQuotaLifecycleTreatsZeroUseResponseHeaderAsConfirmedCallEvidence(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	oldStartMS := quotaLifecycleBaseMS
	firstCallAtMS := oldStartMS + 2*quotaLifecycleDayMS
	service := newQuotaSnapshotTestService(t, firstCallAtMS+quotaLifecycleDayMS)
	oldCycle := quotaLifecycleFixedWindow("weekly", "weekly", oldStartMS, durationSeconds, 65)
	writeQuotaLifecycleObservation(t, service, "complete", oldStartMS+quotaLifecycleHourMS, []WindowInput{oldCycle})

	firstCall := quotaLifecycleFixedWindow("weekly", "weekly", firstCallAtMS, durationSeconds, 0)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"partial", "response_header", "header-zero-first-call", "codex:quota-windows",
			firstCallAtMS, []WindowInput{firstCall},
		),
	}}); err != nil {
		t.Fatalf("write zero-use Header call evidence: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != firstCallAtMS ||
		window.CurrentCycle.State != "active" || window.PreviousCycle == nil ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != firstCallAtMS {
		t.Fatalf("zero-use Header call lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleNormalizesStoredProvisionalDriftChainWithoutDeletingRows(t *testing.T) {
	location := time.FixedZone("UTC+8", 8*60*60)
	at := func(day, hour, minute int) int64 {
		return time.Date(2026, time.August, day, hour, minute, 0, 0, location).UnixMilli()
	}
	const durationSeconds = int64(7 * 24 * 60 * 60)
	oldStartMS := at(9, 8, 28)
	oldEndMS := at(16, 8, 28)
	provisionalStartMS := at(11, 9, 24)
	confirmedStartMS := at(11, 9, 27)
	service, path := newQuotaSnapshotTestServiceWithPath(t, at(12, 8, 0))
	oldCycle := quotaLifecycleFixedWindow("weekly", "weekly", oldStartMS, durationSeconds, 65)
	writeQuotaLifecycleObservation(t, service, "complete", at(10, 8, 30), []WindowInput{oldCycle})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy lifecycle database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var activationID, oldCycleID int64
	if err := db.QueryRow(`select activation_id, id from account_quota_cycles
		where actual_end_ms is null limit 1`).Scan(&activationID, &oldCycleID); err != nil {
		t.Fatalf("read active lifecycle IDs: %v", err)
	}
	if _, err := db.Exec(`update account_quota_cycles set
		state = 'closed', actual_end_ms = ?, end_reason = 'early_reset' where id = ?`,
		provisionalStartMS, oldCycleID); err != nil {
		t.Fatalf("close original legacy cycle: %v", err)
	}
	insertCycle := func(key, state string, startMS int64, endMS *int64, endReason string) int64 {
		t.Helper()
		result, insertErr := db.Exec(`insert into account_quota_cycles (
			activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
			actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
			created_at_ms, updated_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, 'exact', ?, ?, ?)`,
			activationID, key, state, startMS, startMS+durationSeconds*1000,
			startMS, endMS, durationSeconds, endReason, startMS, startMS,
		)
		if insertErr != nil {
			t.Fatalf("insert legacy cycle %s: %v", key, insertErr)
		}
		id, insertErr := result.LastInsertId()
		if insertErr != nil {
			t.Fatalf("read legacy cycle %s ID: %v", key, insertErr)
		}
		return id
	}
	provisionalEndMS := confirmedStartMS
	confirmedCycleID := insertCycle("legacy-confirmed", "closed", provisionalStartMS, &provisionalEndMS, "early_reset")
	provisionalCycleID := insertCycle("legacy-provisional", "active", confirmedStartMS, nil, "")

	insertSnapshot := func(cycleID int64, source, sourceID string, observedAtMS, startMS int64, usedPercent float64) {
		t.Helper()
		_, insertErr := db.Exec(`insert into account_quota_snapshots (
			logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind,
			scope_fingerprint, content_hash, source, source_observation_id,
			observed_at_ms, boundary_accuracy, cycle_start_ms, cycle_end_ms,
			duration_seconds, used_percent, created_at_ms
		) select logical_window_id, activation_id, ?, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind,
			scope_fingerprint, ?, ?, ?, ?, 'exact', ?, ?, ?, ?, ?
			from account_quota_snapshots where cycle_id = ? limit 1`,
			cycleID, sourceID, source, sourceID, observedAtMS,
			startMS, startMS+durationSeconds*1000, durationSeconds, usedPercent, observedAtMS,
			oldCycleID,
		)
		if insertErr != nil {
			t.Fatalf("insert legacy snapshot %s: %v", sourceID, insertErr)
		}
	}
	insertSnapshot(confirmedCycleID, "response_header", "legacy-header-0924", provisionalStartMS, provisionalStartMS, 0)
	insertSnapshot(provisionalCycleID, "api_query", "legacy-api-0927", confirmedStartMS, confirmedStartMS, 0)
	child := quotaLifecycleFixedWindow("five-hour", "five_hour", confirmedStartMS, 5*60*60, 0)
	child.RelationshipKind = "concurrent_subwindow"
	child.ContainerWindowID = "weekly"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"partial", "response_header", "legacy-child-header", "codex:quota-windows",
			at(11, 9, 28), []WindowInput{child},
		),
	}}); err != nil {
		t.Fatalf("write legacy child cycle: %v", err)
	}
	var storedParentCycleID int64
	if err := db.QueryRow(`select c.parent_cycle_id
		from account_quota_cycles c
		join account_quota_window_activations a on a.id = c.activation_id
		join account_quota_windows w on w.id = a.window_id
		where w.provider_window_id = 'five-hour' and c.actual_end_ms is null`).Scan(&storedParentCycleID); err != nil {
		t.Fatalf("read stored legacy child parent: %v", err)
	}
	if storedParentCycleID != provisionalCycleID {
		t.Fatalf("stored child parent cycle = %d, want provisional cycle %d", storedParentCycleID, provisionalCycleID)
	}

	windows := queryQuotaLifecycleWindows(t, service, false)
	window := windows["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != provisionalStartMS ||
		window.CurrentCycle.ID != confirmedCycleID || window.CurrentCycle.State != "active" ||
		window.CurrentCycle.ScheduledStartMS == nil ||
		*window.CurrentCycle.ScheduledStartMS != provisionalStartMS ||
		window.PreviousCycle == nil || window.PreviousCycle.ID != oldCycleID ||
		window.PreviousCycle.ScheduledStartMS == nil || *window.PreviousCycle.ScheduledStartMS != oldStartMS ||
		window.PreviousCycle.ScheduledEndMS == nil || *window.PreviousCycle.ScheduledEndMS != oldEndMS ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != provisionalStartMS {
		t.Fatalf("normalized legacy lifecycle = %#v", window)
	}
	childWindow := windows["five-hour"]
	if childWindow.CurrentCycle == nil || childWindow.CurrentCycle.ParentCycleID == nil ||
		*childWindow.CurrentCycle.ParentCycleID != window.CurrentCycle.ID {
		t.Fatalf("normalized child parent cycle: child=%#v weekly=%#v", childWindow, window)
	}
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles where activation_id = ?`, activationID).Scan(&cycleCount); err != nil {
		t.Fatalf("count stored legacy cycles: %v", err)
	}
	if cycleCount != 3 {
		t.Fatalf("stored legacy cycle count = %d, want 3", cycleCount)
	}
}

func TestQuotaLifecycleRequiresConfirmedAbsenceAndReopensNewGeneration(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 10)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 20)
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{fiveHour, weekly})

	writeQuotaLifecycleObservation(t, service, "partial", quotaLifecycleBaseMS+2*quotaLifecycleHourMS, []WindowInput{weekly})
	if got := queryQuotaLifecycleWindows(t, service, false)["five-hour"].Availability; got != "active" {
		t.Fatalf("partial omission availability = %q, want active", got)
	}

	firstMissingAtMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	writeQuotaLifecycleObservation(t, service, "complete", firstMissingAtMS, []WindowInput{weekly})
	if got := queryQuotaLifecycleWindows(t, service, false)["five-hour"].Availability; got != "pending_absent" {
		t.Fatalf("first complete omission availability = %q, want pending_absent", got)
	}
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+4*quotaLifecycleHourMS, []WindowInput{weekly})
	if _, ok := queryQuotaLifecycleWindows(t, service, false)["five-hour"]; ok {
		t.Fatal("confirmed inactive five-hour window remained in default query")
	}
	inactive := queryQuotaLifecycleWindows(t, service, true)["five-hour"]
	if inactive.Availability != "inactive" || inactive.DeactivatedAtMS == nil ||
		*inactive.DeactivatedAtMS != firstMissingAtMS || inactive.ActivationGeneration != 1 {
		t.Fatalf("inactive lifecycle = %#v", inactive)
	}

	reopenedFiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS+5*quotaLifecycleHourMS, 5*60*60, 1)
	writeQuotaLifecycleObservation(t, service, "partial", quotaLifecycleBaseMS+5*quotaLifecycleHourMS+1_000, []WindowInput{reopenedFiveHour})
	reopened := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if reopened.Availability != "active" || reopened.ActivationGeneration != 2 || reopened.DeactivatedAtMS != nil ||
		reopened.CurrentCycle == nil || reopened.PreviousCycle != nil ||
		reopened.RelationshipKind != "concurrent_subwindow" || reopened.ContainerWindowID != "weekly" ||
		reopened.CurrentCycle.ParentCycleID == nil {
		t.Fatalf("reopened lifecycle = %#v", reopened)
	}
}

func TestQueryPrefersNewerLegacySnapshotDuringPartialLifecycleMigration(t *testing.T) {
	nowMS := quotaLifecycleBaseMS + 2*quotaLifecycleDayMS
	service, path := newQuotaSnapshotTestServiceWithPath(t, nowMS)
	olderObservedAtMS := quotaLifecycleBaseMS + quotaLifecycleHourMS
	newerObservedAtMS := olderObservedAtMS + quotaLifecycleHourMS
	older := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	writeQuotaLifecycleObservation(t, service, "partial", olderObservedAtMS, []WindowInput{older})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open partial migration database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var accountKey string
	if err := db.QueryRow(`select account_key from account_quota_snapshots limit 1`).Scan(&accountKey); err != nil {
		t.Fatalf("read quota account key: %v", err)
	}
	newCycleStartMS := quotaLifecycleBaseMS + quotaLifecycleDayMS
	newCycleEndMS := newCycleStartMS + 7*quotaLifecycleDayMS
	if _, err := db.Exec(`insert into account_quota_snapshots (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, model_ids_json, source, source_observation_id,
		observed_at_ms, boundary_accuracy, cycle_start_ms, cycle_end_ms,
		duration_seconds, used_percent, remaining_percent, created_at_ms
	) values (?, 'codex', 'weekly', 'weekly', 'fixed', 'all', '[]',
		'inspection', 'legacy-newer', ?, 'exact', ?, ?, ?, 80, 20, ?)`,
		accountKey,
		newerObservedAtMS,
		newCycleStartMS,
		newCycleEndMS,
		int64(7*24*60*60),
		newerObservedAtMS,
	); err != nil {
		t.Fatalf("insert newer unmigrated snapshot: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.ObservedAtMS != newerObservedAtMS || window.SourceObservationID != "legacy-newer" ||
		window.UsedPercent == nil || *window.UsedPercent != 80 {
		t.Fatalf("partially migrated quota selection = %#v", window)
	}
}

func TestQueryKeepsNewerLifecycleSnapshotAheadOfOlderLegacyEvidence(t *testing.T) {
	nowMS := quotaLifecycleBaseMS + 2*quotaLifecycleDayMS
	service, path := newQuotaSnapshotTestServiceWithPath(t, nowMS)
	olderObservedAtMS := quotaLifecycleBaseMS + quotaLifecycleHourMS
	newerObservedAtMS := olderObservedAtMS + quotaLifecycleHourMS
	current := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 20)
	current.BoundaryAccuracy = "estimated"
	writeQuotaLifecycleObservation(t, service, "partial", newerObservedAtMS, []WindowInput{current})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open partial migration database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var accountKey string
	if err := db.QueryRow(`select account_key from account_quota_snapshots limit 1`).Scan(&accountKey); err != nil {
		t.Fatalf("read quota account key: %v", err)
	}
	legacyCycleStartMS := quotaLifecycleBaseMS + quotaLifecycleDayMS
	legacyCycleEndMS := legacyCycleStartMS + 7*quotaLifecycleDayMS
	if _, err := db.Exec(`insert into account_quota_snapshots (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, model_ids_json, source, source_observation_id,
		observed_at_ms, boundary_accuracy, cycle_start_ms, cycle_end_ms,
		duration_seconds, used_percent, remaining_percent, created_at_ms
	) values (?, 'codex', 'weekly', 'weekly', 'fixed', 'all', '[]',
		'inspection', 'legacy-older', ?, 'exact', ?, ?, ?, 80, 20, ?)`,
		accountKey,
		olderObservedAtMS,
		legacyCycleStartMS,
		legacyCycleEndMS,
		int64(7*24*60*60),
		olderObservedAtMS,
	); err != nil {
		t.Fatalf("insert older unmigrated snapshot: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.ObservedAtMS != newerObservedAtMS || window.SourceObservationID == "legacy-older" ||
		window.UsedPercent == nil || *window.UsedPercent != 20 {
		t.Fatalf("partially migrated quota selection = %#v", window)
	}
}

func TestQuotaLifecyclePreservesSubwindowRelationshipUntilContainerAbsenceIsConfirmed(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+2*quotaLifecycleDayMS)
	weekly := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 10)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 20)
	fiveHour.RelationshipKind = "concurrent_subwindow"
	fiveHour.ContainerWindowID = "weekly"
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+quotaLifecycleHourMS,
		[]WindowInput{fiveHour, weekly},
	)

	childWithoutRelationship := fiveHour
	childWithoutRelationship.RelationshipKind = ""
	childWithoutRelationship.ContainerWindowID = ""
	firstMissingAtMS := quotaLifecycleBaseMS + 2*quotaLifecycleHourMS
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		firstMissingAtMS,
		[]WindowInput{childWithoutRelationship},
	)
	pending := queryQuotaLifecycleWindows(t, service, true)
	if pending["weekly"].Availability != "pending_absent" ||
		pending["five-hour"].RelationshipKind != "concurrent_subwindow" ||
		pending["five-hour"].ContainerWindowID != "weekly" ||
		pending["five-hour"].CurrentCycle == nil ||
		pending["five-hour"].CurrentCycle.ParentCycleID == nil ||
		pending["weekly"].CurrentCycle == nil ||
		*pending["five-hour"].CurrentCycle.ParentCycleID != pending["weekly"].CurrentCycle.ID {
		t.Fatalf("pending container relationship: five-hour=%#v weekly=%#v", pending["five-hour"], pending["weekly"])
	}

	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+3*quotaLifecycleHourMS,
		[]WindowInput{childWithoutRelationship},
	)
	inactive := queryQuotaLifecycleWindows(t, service, true)
	if inactive["weekly"].Availability != "inactive" ||
		inactive["five-hour"].RelationshipKind != "" ||
		inactive["five-hour"].ContainerWindowID != "" ||
		inactive["five-hour"].CurrentCycle == nil ||
		inactive["five-hour"].CurrentCycle.ParentCycleID != nil {
		t.Fatalf("inactive container relationship: five-hour=%#v weekly=%#v", inactive["five-hour"], inactive["weekly"])
	}
}

func TestQuotaLifecycleAcceptsCompleteEmptyInventory(t *testing.T) {
	service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	fiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", quotaLifecycleBaseMS, 5*60*60, 20)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{fiveHour})
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+2*quotaLifecycleHourMS, nil)
	if got := queryQuotaLifecycleWindows(t, service, false)["five-hour"].Availability; got != "pending_absent" {
		t.Fatalf("first empty inventory availability = %q, want pending_absent", got)
	}
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+3*quotaLifecycleHourMS, []WindowInput{})
	if windows := queryQuotaLifecycleWindows(t, service, false); len(windows) != 0 {
		t.Fatalf("confirmed empty inventory windows = %#v", windows)
	}
}

func TestQuotaCycleResponseRequiresReliableCurrentBoundaryForForecast(t *testing.T) {
	scheduledEndMS := quotaLifecycleBaseMS + quotaLifecycleHourMS
	durationSeconds := int64(60 * 60)
	base := model.AccountQuotaCycle{
		State:            "active",
		ActualStartMS:    quotaLifecycleBaseMS,
		ScheduledEndMS:   &scheduledEndMS,
		BoundaryAccuracy: "exact",
		DurationSeconds:  &durationSeconds,
	}

	if response := quotaCycleResponse(&base, true); response == nil || !response.ForecastEligible {
		t.Fatalf("reliable current cycle = %#v", response)
	}
	estimated := base
	estimated.BoundaryAccuracy = "estimated"
	if response := quotaCycleResponse(&estimated, true); response == nil || response.ForecastEligible {
		t.Fatalf("estimated current cycle = %#v", response)
	}
	missingEnd := base
	missingEnd.ScheduledEndMS = nil
	if response := quotaCycleResponse(&missingEnd, true); response == nil || response.ForecastEligible {
		t.Fatalf("current cycle without scheduled end = %#v", response)
	}
}

func TestQuotaLifecycleScheduledRolloverUsesScheduledBoundaryAfterIdleGap(t *testing.T) {
	rolloverAtMS := quotaLifecycleBaseMS + 7*quotaLifecycleDayMS
	firstUseAtMS := rolloverAtMS + 2*quotaLifecycleHourMS
	service := newQuotaSnapshotTestService(t, rolloverAtMS+quotaLifecycleDayMS)
	first := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, 7*24*60*60, 80)
	writeQuotaLifecycleObservation(t, service, "complete", rolloverAtMS-quotaLifecycleHourMS, []WindowInput{first})
	second := quotaLifecycleFixedWindow("weekly", "weekly", rolloverAtMS, 7*24*60*60, 1)
	writeQuotaLifecycleObservation(t, service, "complete", firstUseAtMS, []WindowInput{second})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != rolloverAtMS ||
		window.PreviousCycle == nil || window.PreviousCycle.EndReason != "scheduled" ||
		!window.PreviousCycle.ForecastEligible || window.PreviousCycle.ActualEndMS == nil ||
		*window.PreviousCycle.ActualEndMS != rolloverAtMS {
		t.Fatalf("scheduled rollover after idle gap = %#v", window)
	}
}

func TestQuotaLifecycleTreatsNegativeBoundaryJitterAsScheduledRollover(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	oldStartMS := quotaLifecycleBaseMS
	oldEndMS := oldStartMS + durationSeconds*1000
	nextStartMS := oldEndMS - 5*1000
	nextEndMS := nextStartMS + durationSeconds*1000
	observedAtMS := oldEndMS + 5*60*1000
	service := newQuotaSnapshotTestService(t, observedAtMS+quotaLifecycleHourMS)

	first := quotaLifecycleFixedWindow("weekly", "weekly", oldStartMS, durationSeconds, 20)
	writeQuotaLifecycleObservation(t, service, "complete", oldStartMS+quotaLifecycleHourMS, []WindowInput{first})

	next := quotaLifecycleFixedWindow("weekly", "weekly", nextStartMS, durationSeconds, 8)
	next.Source = "api_query"
	next.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-negative-jitter", "codex:quota-windows",
			observedAtMS, []WindowInput{next},
		),
	}}); err != nil {
		t.Fatalf("write negative-jitter observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.PreviousCycle == nil {
		t.Fatalf("negative-jitter rollover did not expose both cycles: %#v", window)
	}
	if window.CurrentCycle.ID == window.PreviousCycle.ID {
		t.Fatalf("negative-jitter rollover reused the active cycle: %#v", window)
	}
	if window.PreviousCycle.State != "closed" || window.PreviousCycle.EndReason != "scheduled" ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != oldEndMS {
		t.Fatalf("negative-jitter previous cycle = %#v", window.PreviousCycle)
	}
	if window.CurrentCycle.ActualStartMS != oldEndMS ||
		window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != nextStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != nextEndMS {
		t.Fatalf("negative-jitter current cycle = %#v", window.CurrentCycle)
	}
	if window.CurrentCycle.ActualStartMS != *window.PreviousCycle.ActualEndMS {
		t.Fatalf("negative-jitter transition has overlap or gap: %#v", window)
	}
}

func TestQuotaLifecycleNegativeBoundaryJitterCanonicalizesIndependentActualTransition(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	oldStartMS := quotaLifecycleBaseMS
	oldEndMS := oldStartMS + durationSeconds*1000
	actualTransitionMS := oldStartMS + 4*quotaLifecycleHourMS
	nextStartMS := oldEndMS - 5*1000
	nextEndMS := nextStartMS + durationSeconds*1000
	observedAtMS := oldEndMS + 5*60*1000
	service := newQuotaSnapshotTestService(t, observedAtMS+quotaLifecycleHourMS)

	initial := quotaLifecycleFixedWindow("five-hour", "five_hour", oldStartMS, durationSeconds, 75)
	writeQuotaLifecycleObservation(t, service, "complete", oldStartMS+quotaLifecycleHourMS, []WindowInput{initial})

	reset := quotaLifecycleFixedWindow("five-hour", "five_hour", oldStartMS, durationSeconds, 1)
	reset.Source = "response_header"
	reset.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-early-reset", "codex:quota-windows",
			actualTransitionMS, []WindowInput{reset},
		),
	}}); err != nil {
		t.Fatalf("write independent actual transition: %v", err)
	}

	resetted := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if resetted.CurrentCycle == nil || resetted.CurrentCycle.ActualStartMS != actualTransitionMS ||
		resetted.CurrentCycle.ScheduledStartMS == nil || *resetted.CurrentCycle.ScheduledStartMS != oldStartMS {
		t.Fatalf("independent actual transition was not established: %#v", resetted)
	}
	oldCycleID := resetted.CurrentCycle.ID

	next := quotaLifecycleFixedWindow("five-hour", "five_hour", nextStartMS, durationSeconds, 8)
	next.Source = "api_query"
	next.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-negative-jitter-after-reset", "codex:quota-windows",
			observedAtMS, []WindowInput{next},
		),
	}}); err != nil {
		t.Fatalf("write negative-jitter observation after actual transition: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.PreviousCycle == nil || window.PreviousCycle.ID != oldCycleID {
		t.Fatalf("negative-jitter rollover lost the independent transition cycle: %#v", window)
	}
	if window.PreviousCycle.ActualStartMS != actualTransitionMS ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != oldEndMS ||
		window.PreviousCycle.EndReason != "scheduled" {
		t.Fatalf("negative-jitter closed cycle crossed the provider reset: %#v", window.PreviousCycle)
	}
	if window.CurrentCycle.ActualStartMS != oldEndMS ||
		window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != nextStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != nextEndMS {
		t.Fatalf("negative-jitter next cycle did not use the canonical transition: %#v", window.CurrentCycle)
	}
	if window.CurrentCycle.ActualStartMS != *window.PreviousCycle.ActualEndMS {
		t.Fatalf("negative-jitter transition has overlap or gap after actual reset: %#v", window)
	}
}

func TestQuotaLifecycleDoesNotUseProvisionalZeroAPINegativeJitterForScheduledRollover(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	oldStartMS := quotaLifecycleBaseMS
	oldEndMS := oldStartMS + durationSeconds*1000
	provisionalStartMS := oldEndMS - 5*1000
	observedAtMS := oldEndMS + 30*1000
	service, path := newQuotaSnapshotTestServiceWithPath(t, observedAtMS+quotaLifecycleHourMS)

	oldCycle := quotaLifecycleFixedWindow("weekly", "weekly", oldStartMS, durationSeconds, 65)
	writeQuotaLifecycleObservation(t, service, "complete", oldStartMS+quotaLifecycleHourMS, []WindowInput{oldCycle})
	initial := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if initial.CurrentCycle == nil {
		t.Fatalf("initial provisional-zero lifecycle = %#v", initial)
	}
	oldCycleID := initial.CurrentCycle.ID

	provisional := quotaLifecycleFixedWindow("weekly", "weekly", provisionalStartMS, durationSeconds, 0)
	provisional.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-negative-jitter-provisional", "codex:quota-windows",
			observedAtMS, []WindowInput{provisional},
		),
	}}); err != nil {
		t.Fatalf("write provisional negative-jitter API boundary: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != oldCycleID ||
		window.CurrentCycle.State != "active" || window.PreviousCycle != nil {
		t.Fatalf("provisional negative-jitter API boundary changed lifecycle = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open provisional lifecycle database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount, provisionalSnapshotCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count provisional lifecycle cycles: %v", err)
	}
	if err := db.QueryRow(`select count(*) from account_quota_snapshots
		where source_observation_id = 'api-negative-jitter-provisional'
			and cycle_id is null and boundary_accuracy = 'unknown'`).Scan(&provisionalSnapshotCount); err != nil {
		t.Fatalf("count unassigned provisional snapshot: %v", err)
	}
	if cycleCount != 1 || provisionalSnapshotCount != 1 {
		t.Fatalf("cycle_count=%d provisional_snapshot_count=%d, want 1 and 1", cycleCount, provisionalSnapshotCount)
	}
}

func TestQuotaLifecycleExposesFiveHourAndWeeklyScheduledGapsAsPrevious(t *testing.T) {
	const gapMS = int64(8 * 60 * 1000)
	weeklyStartMS := quotaLifecycleBaseMS
	fiveHourStartMS := quotaLifecycleBaseMS
	weeklyEndMS := weeklyStartMS + 7*24*60*60*1000
	fiveHourEndMS := fiveHourStartMS + 5*60*60*1000
	weeklyNextStartMS := weeklyEndMS + gapMS
	fiveHourNextStartMS := fiveHourEndMS + gapMS
	service := newQuotaSnapshotTestService(t, weeklyNextStartMS+quotaLifecycleHourMS)

	firstWeekly := quotaLifecycleFixedWindow("weekly", "weekly", weeklyStartMS, 7*24*60*60, 80)
	firstFiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", fiveHourStartMS, 5*60*60, 70)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{
		firstFiveHour,
		firstWeekly,
	})

	secondWeekly := quotaLifecycleFixedWindow("weekly", "weekly", weeklyNextStartMS, 7*24*60*60, 1)
	secondFiveHour := quotaLifecycleFixedWindow("five-hour", "five_hour", fiveHourNextStartMS, 5*60*60, 1)
	writeQuotaLifecycleObservation(t, service, "complete", weeklyNextStartMS+quotaLifecycleHourMS, []WindowInput{
		secondFiveHour,
		secondWeekly,
	})

	windows := queryQuotaLifecycleWindows(t, service, false)
	for id, bounds := range map[string][3]int64{
		"five-hour": {fiveHourStartMS, fiveHourEndMS, fiveHourNextStartMS},
		"weekly":    {weeklyStartMS, weeklyEndMS, weeklyNextStartMS},
	} {
		wantStart, wantEnd, wantCurrentStart := bounds[0], bounds[1], bounds[2]
		window := windows[id]
		if window.CurrentCycle == nil || window.PreviousCycle == nil ||
			window.PreviousCycle.ActualStartMS != wantStart || window.PreviousCycle.ActualEndMS == nil ||
			*window.PreviousCycle.ActualEndMS != wantEnd || window.PreviousCycle.EndReason != "scheduled" ||
			window.PreviousCycle.ActivationID != window.CurrentCycle.ActivationID ||
			window.CurrentCycle.ActualStartMS != wantCurrentStart {
			t.Fatalf("%s scheduled gap previous lifecycle = %#v", id, window)
		}
	}
}

func TestQuotaLifecycleAcceptsZeroUseAPIBoundaryAtScheduledRollover(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	rolloverAtMS := quotaLifecycleBaseMS + durationSeconds*1000
	service := newQuotaSnapshotTestService(t, rolloverAtMS+quotaLifecycleDayMS)
	first := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, durationSeconds, 80)
	writeQuotaLifecycleObservation(t, service, "complete", rolloverAtMS-quotaLifecycleHourMS, []WindowInput{first})

	second := quotaLifecycleFixedWindow("weekly", "weekly", rolloverAtMS, durationSeconds, 0)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-scheduled-rollover", "codex:quota-windows",
			rolloverAtMS+1_000, []WindowInput{second},
		),
	}}); err != nil {
		t.Fatalf("write zero-use API scheduled rollover: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle != nil || window.PreviousCycle == nil ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != rolloverAtMS ||
		window.PreviousCycle.EndReason != "scheduled" {
		t.Fatalf("zero-use API scheduled rollover lifecycle = %#v", window)
	}

	confirmed := quotaLifecycleFixedWindow("weekly", "weekly", rolloverAtMS, durationSeconds, 0)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"partial", "response_header", "header-after-scheduled-rollover", "codex:quota-windows",
			rolloverAtMS+2_000, []WindowInput{confirmed},
		),
	}}); err != nil {
		t.Fatalf("write confirmed successor: %v", err)
	}
	window = queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.State != "active" || window.CurrentCycle.ActualStartMS != rolloverAtMS ||
		window.PreviousCycle == nil || window.PreviousCycle.EndReason != "scheduled" {
		t.Fatalf("confirmed successor after idle rollover = %#v", window)
	}
}

func TestQuotaLifecycleRejectsUnreliableScheduledRolloverBoundary(t *testing.T) {
	const durationSeconds = int64(7 * 24 * 60 * 60)
	rolloverAtMS := quotaLifecycleBaseMS + durationSeconds*1000
	service := newQuotaSnapshotTestService(t, rolloverAtMS+quotaLifecycleDayMS)
	first := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, durationSeconds, 80)
	writeQuotaLifecycleObservation(t, service, "complete", rolloverAtMS-quotaLifecycleHourMS, []WindowInput{first})

	unreliable := quotaLifecycleFixedWindow("weekly", "weekly", rolloverAtMS, durationSeconds, 10)
	unreliable.BoundaryAccuracy = "estimated"
	writeQuotaLifecycleObservation(t, service, "complete", rolloverAtMS+1_000, []WindowInput{unreliable})

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != rolloverAtMS ||
		window.PreviousCycle != nil {
		t.Fatalf("unreliable scheduled rollover changed lifecycle = %#v", window)
	}
}

func TestQuotaLifecycleRefreshesExpiredBoundaryFromFreshOverlappingObservation(t *testing.T) {
	tests := []struct {
		name                string
		source              string
		sourceObservationID string
		freshAccuracy       string
	}{
		{name: "exact api boundary", source: "api_query", sourceObservationID: "api-expired-refresh", freshAccuracy: "exact"},
		{name: "derived header boundary", source: "response_header", sourceObservationID: "header-expired-refresh", freshAccuracy: "derived"},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			const durationSeconds = int64(5 * 60 * 60)
			firstStartMS := quotaLifecycleBaseMS
			firstEndMS := firstStartMS + durationSeconds*1000
			freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
			freshEndMS := freshStartMS + durationSeconds*1000
			refreshAtMS := firstEndMS + quotaLifecycleHourMS
			service, path := newQuotaSnapshotTestServiceWithPath(t, refreshAtMS+quotaLifecycleHourMS)

			first := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 40)
			writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})
			initial := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
			if initial.CurrentCycle == nil {
				t.Fatalf("initial fixed lifecycle = %#v", initial)
			}
			initialCycleID := initial.CurrentCycle.ID

			fresh := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 45)
			fresh.Source = testCase.source
			fresh.BoundaryAccuracy = testCase.freshAccuracy
			if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
				quotaLifecycleWriteEntryWithObservation(
					"complete", testCase.source, testCase.sourceObservationID, "codex:quota-windows",
					refreshAtMS, []WindowInput{fresh},
				),
			}}); err != nil {
				t.Fatalf("write fresh overlapping observation: %v", err)
			}

			window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
			if window.CurrentCycle == nil || window.CurrentCycle.ID != initialCycleID || window.PreviousCycle != nil {
				t.Fatalf("expired boundary refresh split the cycle: %#v", window)
			}
			if window.CurrentCycle.ActualStartMS != freshStartMS ||
				window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
				window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS ||
				window.CurrentCycle.DurationSeconds == nil || *window.CurrentCycle.DurationSeconds != durationSeconds ||
				window.CurrentCycle.BoundaryAccuracy != testCase.freshAccuracy {
				t.Fatalf("expired cycle boundary was not refreshed: %#v", window.CurrentCycle)
			}
			if window.CycleStartMS == nil || *window.CycleStartMS != freshStartMS ||
				window.CycleEndMS == nil || *window.CycleEndMS != freshEndMS {
				t.Fatalf("window boundary did not follow refreshed cycle: %#v", window)
			}
			if window.Stale {
				t.Fatalf("refreshed window must not be stale: %#v", window)
			}

			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatalf("open expired-refresh database: %v", err)
			}
			t.Cleanup(func() { _ = db.Close() })
			var cycleCount int
			if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
				t.Fatalf("count expired-refresh cycles: %v", err)
			}
			if cycleCount != 1 {
				t.Fatalf("expired-refresh cycle count = %d, want 1", cycleCount)
			}
		})
	}
}

func TestQuotaLifecycleRefreshesExpiredCalendarBoundaryFromFreshOverlappingObservation(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
	freshEndMS := freshStartMS + durationSeconds*1000
	refreshAtMS := firstEndMS + quotaLifecycleHourMS
	service, path := newQuotaSnapshotTestServiceWithPath(t, refreshAtMS+quotaLifecycleHourMS)

	first := quotaLifecycleFixedWindow("calendar-week", "weekly", firstStartMS, durationSeconds, 40)
	first.WindowMode = "calendar"
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})
	initial := queryQuotaLifecycleWindows(t, service, false)["calendar-week"]
	if initial.CurrentCycle == nil {
		t.Fatalf("initial calendar lifecycle = %#v", initial)
	}
	initialCycleID := initial.CurrentCycle.ID

	fresh := quotaLifecycleFixedWindow("calendar-week", "weekly", freshStartMS, durationSeconds, 45)
	fresh.WindowMode = "calendar"
	fresh.Source = "response_header"
	fresh.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-calendar-refresh", "codex:quota-windows",
			refreshAtMS, []WindowInput{fresh},
		),
	}}); err != nil {
		t.Fatalf("write fresh overlapping calendar observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["calendar-week"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != initialCycleID || window.PreviousCycle != nil {
		t.Fatalf("calendar expired refresh split the cycle: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS ||
		window.CurrentCycle.DurationSeconds == nil || *window.CurrentCycle.DurationSeconds != durationSeconds ||
		window.CurrentCycle.BoundaryAccuracy != "derived" {
		t.Fatalf("calendar cycle boundary was not refreshed: %#v", window.CurrentCycle)
	}
	if window.CycleStartMS == nil || *window.CycleStartMS != freshStartMS ||
		window.CycleEndMS == nil || *window.CycleEndMS != freshEndMS {
		t.Fatalf("window boundary did not follow refreshed calendar cycle: %#v", window)
	}
	if window.Stale {
		t.Fatalf("refreshed calendar window must not be stale: %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open calendar-refresh database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count calendar-refresh cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("calendar-refresh cycle count = %d, want 1", cycleCount)
	}
}

func TestQuotaLifecycleKeepsExpiredBoundaryGuardBeforeScheduledEnd(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	candidateStartMS := firstStartMS + 2*quotaLifecycleHourMS
	service := newQuotaSnapshotTestService(t, firstEndMS-quotaLifecycleHourMS)

	first := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 40)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})

	candidate := quotaLifecycleFixedWindow("five-hour", "five_hour", candidateStartMS, durationSeconds, 45)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+4*quotaLifecycleHourMS, []WindowInput{candidate})

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ActualStartMS != firstStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != firstEndMS ||
		window.PreviousCycle != nil {
		t.Fatalf("pre-expiry candidate changed lifecycle = %#v", window)
	}
	if window.CycleStartMS == nil || *window.CycleStartMS != firstStartMS ||
		window.CycleEndMS == nil || *window.CycleEndMS != firstEndMS {
		t.Fatalf("pre-expiry candidate adopted fresh boundary = %#v", window)
	}
}

func TestQuotaLifecycleDoesNotReplaceFreshCurrentBoundaryWithLaterExpiredExactEvidence(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
	freshEndMS := freshStartMS + durationSeconds*1000
	refreshAtMS := firstEndMS + quotaLifecycleHourMS
	expiredAtMS := refreshAtMS + 10*60*1000
	service, path := newQuotaSnapshotTestServiceWithPath(t, expiredAtMS+50*60*1000)

	first := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 40)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})

	fresh := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 45)
	fresh.Source = "response_header"
	fresh.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-expired-refresh", "codex:quota-windows",
			refreshAtMS, []WindowInput{fresh},
		),
	}}); err != nil {
		t.Fatalf("write fresh overlapping observation: %v", err)
	}
	refreshed := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if refreshed.CurrentCycle == nil || refreshed.CurrentCycle.ScheduledStartMS == nil ||
		*refreshed.CurrentCycle.ScheduledStartMS != freshStartMS ||
		refreshed.CurrentCycle.ScheduledEndMS == nil || *refreshed.CurrentCycle.ScheduledEndMS != freshEndMS ||
		refreshed.CurrentCycle.BoundaryAccuracy != "derived" || refreshed.Stale {
		t.Fatalf("fresh derived boundary was not refreshed: %#v", refreshed)
	}
	currentCycleID := refreshed.CurrentCycle.ID

	expired := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 46)
	writeQuotaLifecycleObservation(t, service, "complete", expiredAtMS, []WindowInput{expired})

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != currentCycleID || window.PreviousCycle != nil {
		t.Fatalf("expired exact evidence split or replaced the cycle: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS ||
		window.CurrentCycle.BoundaryAccuracy != "derived" {
		t.Fatalf("expired exact evidence replaced the current boundary: %#v", window.CurrentCycle)
	}
	if window.CycleStartMS == nil || *window.CycleStartMS != freshStartMS ||
		window.CycleEndMS == nil || *window.CycleEndMS != freshEndMS || window.Stale {
		t.Fatalf("window boundary did not keep the fresh current cycle: %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open expired-evidence database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count expired-evidence cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("expired-evidence cycle count = %d, want 1", cycleCount)
	}
}

func TestQuotaLifecycleExpiredBoundaryRefreshPreservesConfirmedResetTransition(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	resetAtMS := firstStartMS + 4*quotaLifecycleHourMS
	freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
	freshEndMS := freshStartMS + durationSeconds*1000
	refreshAtMS := firstEndMS + quotaLifecycleHourMS
	service, path := newQuotaSnapshotTestServiceWithPath(t, refreshAtMS+quotaLifecycleHourMS)

	initial := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 75)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+3*quotaLifecycleHourMS, []WindowInput{initial})

	reset := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 1)
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS, []WindowInput{reset})

	resetted := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if resetted.PreviousCycle == nil || resetted.PreviousCycle.ActualEndMS == nil ||
		*resetted.PreviousCycle.ActualEndMS != resetAtMS ||
		resetted.CurrentCycle == nil || resetted.CurrentCycle.ActualStartMS != resetAtMS ||
		resetted.CurrentCycle.ScheduledStartMS == nil || *resetted.CurrentCycle.ScheduledStartMS != firstStartMS ||
		resetted.CurrentCycle.ScheduledEndMS == nil || *resetted.CurrentCycle.ScheduledEndMS != firstEndMS {
		t.Fatalf("same-boundary counter reset = %#v", resetted)
	}
	currentCycleID := resetted.CurrentCycle.ID
	previousCycleID := resetted.PreviousCycle.ID

	fresh := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 10)
	writeQuotaLifecycleObservation(t, service, "complete", refreshAtMS, []WindowInput{fresh})

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != currentCycleID ||
		window.PreviousCycle == nil || window.PreviousCycle.ID != previousCycleID {
		t.Fatalf("expired refresh changed cycle identity: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS {
		t.Fatalf("expired refresh did not update scheduled boundary: %#v", window.CurrentCycle)
	}
	if window.CurrentCycle.ActualStartMS != resetAtMS {
		t.Fatalf("confirmed reset transition was overwritten: %#v", window.CurrentCycle)
	}
	if window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != resetAtMS ||
		window.CurrentCycle.ActualStartMS != *window.PreviousCycle.ActualEndMS {
		t.Fatalf("previous cycle no longer meets the confirmed transition: %#v", window)
	}
	if window.CycleStartMS == nil || *window.CycleStartMS != resetAtMS ||
		window.CycleEndMS == nil || *window.CycleEndMS != freshEndMS || window.Stale {
		t.Fatalf("window boundary = %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open reset-transition database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count reset-transition cycles: %v", err)
	}
	if cycleCount != 2 {
		t.Fatalf("reset-transition cycle count = %d, want 2", cycleCount)
	}
}

func TestQuotaLifecycleAccuracyUpgradeAfterExpiredRefreshPreservesConfirmedResetTransition(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	resetAtMS := firstStartMS + 4*quotaLifecycleHourMS
	freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
	freshEndMS := freshStartMS + durationSeconds*1000
	refreshAtMS := firstEndMS + quotaLifecycleHourMS
	upgradeAtMS := refreshAtMS + 10*60*1000
	service, path := newQuotaSnapshotTestServiceWithPath(t, upgradeAtMS+50*60*1000)

	initial := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 75)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+3*quotaLifecycleHourMS, []WindowInput{initial})

	reset := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 1)
	writeQuotaLifecycleObservation(t, service, "complete", resetAtMS, []WindowInput{reset})

	resetted := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if resetted.PreviousCycle == nil || resetted.PreviousCycle.ActualEndMS == nil ||
		*resetted.PreviousCycle.ActualEndMS != resetAtMS ||
		resetted.CurrentCycle == nil || resetted.CurrentCycle.ActualStartMS != resetAtMS ||
		resetted.CurrentCycle.ScheduledStartMS == nil || *resetted.CurrentCycle.ScheduledStartMS != firstStartMS ||
		resetted.CurrentCycle.ScheduledEndMS == nil || *resetted.CurrentCycle.ScheduledEndMS != firstEndMS {
		t.Fatalf("same-boundary counter reset = %#v", resetted)
	}
	currentCycleID := resetted.CurrentCycle.ID
	previousCycleID := resetted.PreviousCycle.ID

	fresh := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 10)
	fresh.Source = "response_header"
	fresh.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-expired-refresh", "codex:quota-windows",
			refreshAtMS, []WindowInput{fresh},
		),
	}}); err != nil {
		t.Fatalf("write expired refresh observation: %v", err)
	}
	refreshed := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if refreshed.CurrentCycle == nil || refreshed.CurrentCycle.ID != currentCycleID ||
		refreshed.CurrentCycle.ScheduledStartMS == nil || *refreshed.CurrentCycle.ScheduledStartMS != freshStartMS ||
		refreshed.CurrentCycle.ScheduledEndMS == nil || *refreshed.CurrentCycle.ScheduledEndMS != freshEndMS ||
		refreshed.CurrentCycle.BoundaryAccuracy != "derived" || refreshed.CurrentCycle.ActualStartMS != resetAtMS ||
		refreshed.PreviousCycle == nil || refreshed.PreviousCycle.ID != previousCycleID ||
		refreshed.PreviousCycle.ActualEndMS == nil || *refreshed.PreviousCycle.ActualEndMS != resetAtMS {
		t.Fatalf("expired refresh lost the confirmed transition: %#v", refreshed)
	}

	upgrade := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 11)
	upgrade.Source = "api_query"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-boundary-upgrade", "codex:quota-windows",
			upgradeAtMS, []WindowInput{upgrade},
		),
	}}); err != nil {
		t.Fatalf("write accuracy upgrade observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != currentCycleID ||
		window.PreviousCycle == nil || window.PreviousCycle.ID != previousCycleID {
		t.Fatalf("accuracy upgrade changed cycle identity: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS ||
		window.CurrentCycle.BoundaryAccuracy != "exact" || window.CurrentCycle.ActualStartMS != resetAtMS {
		t.Fatalf("accuracy upgrade overwrote the confirmed transition: %#v", window.CurrentCycle)
	}
	if window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != resetAtMS ||
		window.CurrentCycle.ActualStartMS != *window.PreviousCycle.ActualEndMS {
		t.Fatalf("previous cycle no longer meets the confirmed transition: %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open accuracy-upgrade database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count accuracy-upgrade cycles: %v", err)
	}
	if cycleCount != 2 {
		t.Fatalf("accuracy-upgrade cycle count = %d, want 2", cycleCount)
	}
}

func TestQuotaLifecycleExpiredBoundaryEvidenceCannotCreateStaleResetCycle(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
	freshEndMS := freshStartMS + durationSeconds*1000
	refreshAtMS := firstEndMS + quotaLifecycleHourMS
	staleAtMS := refreshAtMS + 10*60*1000
	service, path := newQuotaSnapshotTestServiceWithPath(t, staleAtMS+50*60*1000)

	first := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 40)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})

	fresh := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 45)
	fresh.Source = "response_header"
	fresh.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-expired-refresh", "codex:quota-windows",
			refreshAtMS, []WindowInput{fresh},
		),
	}}); err != nil {
		t.Fatalf("write fresh overlapping observation: %v", err)
	}
	refreshed := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if refreshed.CurrentCycle == nil || refreshed.CurrentCycle.ScheduledStartMS == nil ||
		*refreshed.CurrentCycle.ScheduledStartMS != freshStartMS ||
		refreshed.CurrentCycle.ScheduledEndMS == nil || *refreshed.CurrentCycle.ScheduledEndMS != freshEndMS ||
		refreshed.CurrentCycle.BoundaryAccuracy != "derived" || refreshed.Stale {
		t.Fatalf("fresh derived boundary was not refreshed: %#v", refreshed)
	}

	stale := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 1)
	stale.Source = "api_query"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-stale-reset-evidence", "codex:quota-windows",
			staleAtMS, []WindowInput{stale},
		),
	}}); err != nil {
		t.Fatalf("write stale expired observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.PreviousCycle == nil {
		t.Fatalf("stale boundary evidence did not reconcile a reset: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS {
		t.Fatalf("stale boundary drove the reset cycle timing: %#v", window.CurrentCycle)
	}
	if window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != staleAtMS ||
		window.CurrentCycle.ActualStartMS != staleAtMS {
		t.Fatalf("canonicalized counter reset transition = %#v", window)
	}
	if window.PreviousCycle.ActualStartMS >= *window.PreviousCycle.ActualEndMS {
		t.Fatalf("zero-length reset fragment = %#v", window.PreviousCycle)
	}
	if window.Stale {
		t.Fatalf("current cycle is stale after canonicalized reset: %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open stale-reset database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count stale-reset cycles: %v", err)
	}
	if cycleCount != 2 {
		t.Fatalf("stale-reset cycle count = %d, want 2", cycleCount)
	}
}

func TestQuotaLifecycleUnreliableExpiredBoundaryCannotGainResetAuthority(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
	freshEndMS := freshStartMS + durationSeconds*1000
	refreshAtMS := firstEndMS + quotaLifecycleHourMS
	staleAtMS := refreshAtMS + 10*60*1000
	service, path := newQuotaSnapshotTestServiceWithPath(t, staleAtMS+50*60*1000)

	first := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 40)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})

	fresh := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 45)
	fresh.Source = "response_header"
	fresh.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-expired-refresh", "codex:quota-windows",
			refreshAtMS, []WindowInput{fresh},
		),
	}}); err != nil {
		t.Fatalf("write fresh overlapping observation: %v", err)
	}
	refreshed := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if refreshed.CurrentCycle == nil || refreshed.CurrentCycle.ScheduledStartMS == nil ||
		*refreshed.CurrentCycle.ScheduledStartMS != freshStartMS ||
		refreshed.CurrentCycle.ScheduledEndMS == nil || *refreshed.CurrentCycle.ScheduledEndMS != freshEndMS ||
		refreshed.CurrentCycle.BoundaryAccuracy != "derived" || refreshed.PreviousCycle != nil || refreshed.Stale {
		t.Fatalf("fresh derived boundary was not refreshed: %#v", refreshed)
	}
	currentCycleID := refreshed.CurrentCycle.ID

	stale := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 1)
	stale.Source = "api_query"
	stale.BoundaryAccuracy = "estimated"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-stale-unreliable", "codex:quota-windows",
			staleAtMS, []WindowInput{stale},
		),
	}}); err != nil {
		t.Fatalf("write stale unreliable observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != currentCycleID || window.PreviousCycle != nil {
		t.Fatalf("unreliable expired boundary gained reset authority: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS {
		t.Fatalf("unreliable boundary changed the current boundary: %#v", window.CurrentCycle)
	}
	if window.Stale {
		t.Fatalf("current cycle became stale after unreliable evidence: %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open unreliable-evidence database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count unreliable-evidence cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("unreliable-evidence cycle count = %d, want 1", cycleCount)
	}
}

func TestQuotaLifecycleStaleBoundaryAfterActiveExpiryCannotResetLifecycle(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	firstStartMS := quotaLifecycleBaseMS
	firstEndMS := firstStartMS + durationSeconds*1000
	freshStartMS := firstStartMS + 3*quotaLifecycleHourMS
	freshEndMS := freshStartMS + durationSeconds*1000
	refreshAtMS := firstEndMS + quotaLifecycleHourMS
	staleAtMS := freshEndMS + 10*60*1000
	nextRefreshAtMS := staleAtMS + 10*60*1000
	nextStartMS := freshEndMS - quotaLifecycleHourMS
	nextEndMS := nextStartMS + durationSeconds*1000
	service, path := newQuotaSnapshotTestServiceWithPath(t, nextRefreshAtMS+40*60*1000)

	first := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 40)
	writeQuotaLifecycleObservation(t, service, "complete", firstStartMS+quotaLifecycleHourMS, []WindowInput{first})

	fresh := quotaLifecycleFixedWindow("five-hour", "five_hour", freshStartMS, durationSeconds, 45)
	fresh.Source = "response_header"
	fresh.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-expired-refresh", "codex:quota-windows",
			refreshAtMS, []WindowInput{fresh},
		),
	}}); err != nil {
		t.Fatalf("write fresh overlapping observation: %v", err)
	}
	refreshed := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if refreshed.CurrentCycle == nil || refreshed.CurrentCycle.ScheduledStartMS == nil ||
		*refreshed.CurrentCycle.ScheduledStartMS != freshStartMS ||
		refreshed.CurrentCycle.ScheduledEndMS == nil || *refreshed.CurrentCycle.ScheduledEndMS != freshEndMS ||
		refreshed.PreviousCycle != nil {
		t.Fatalf("fresh derived boundary was not refreshed: %#v", refreshed)
	}
	currentCycleID := refreshed.CurrentCycle.ID

	stale := quotaLifecycleFixedWindow("five-hour", "five_hour", firstStartMS, durationSeconds, 1)
	stale.Source = "api_query"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-stale-after-expiry", "codex:quota-windows",
			staleAtMS, []WindowInput{stale},
		),
	}}); err != nil {
		t.Fatalf("write stale observation after active expiry: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != currentCycleID || window.PreviousCycle != nil {
		t.Fatalf("stale boundary after active expiry split the lifecycle: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != freshStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != freshEndMS ||
		window.CurrentCycle.ActualStartMS != freshStartMS ||
		window.CurrentCycle.BoundaryAccuracy != "derived" {
		t.Fatalf("stale exact evidence rewound the active boundary: %#v", window.CurrentCycle)
	}
	if !window.Stale {
		t.Fatalf("expired preserved boundary must report stale rather than roll back: %#v", window)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open post-expiry database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var staleFragments, cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles
		where actual_end_ms is not null and actual_end_ms <= actual_start_ms`).Scan(&staleFragments); err != nil {
		t.Fatalf("count post-expiry fragments: %v", err)
	}
	if staleFragments != 0 {
		t.Fatalf("post-expiry zero-length fragments = %d, want 0", staleFragments)
	}
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count post-expiry cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("post-expiry cycle count = %d, want 1", cycleCount)
	}

	nextFresh := quotaLifecycleFixedWindow("five-hour", "five_hour", nextStartMS, durationSeconds, 2)
	nextFresh.Source = "response_header"
	nextFresh.BoundaryAccuracy = "derived"
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "response_header", "header-next-fresh", "codex:quota-windows",
			nextRefreshAtMS, []WindowInput{nextFresh},
		),
	}}); err != nil {
		t.Fatalf("write next fresh observation: %v", err)
	}

	window = queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != currentCycleID ||
		window.PreviousCycle != nil || window.Stale {
		t.Fatalf("next fresh boundary misrouted after stale evidence: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != nextStartMS ||
		window.CurrentCycle.ScheduledEndMS == nil || *window.CurrentCycle.ScheduledEndMS != nextEndMS ||
		window.CurrentCycle.ActualStartMS != nextStartMS ||
		window.CurrentCycle.BoundaryAccuracy != "derived" {
		t.Fatalf("next fresh boundary did not refresh the same cycle: %#v", window.CurrentCycle)
	}
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count post-refresh cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("post-refresh cycle count = %d, want 1", cycleCount)
	}
}

func TestQuotaLifecycleAllowsHigherAccuracyCorrectionWithinBoundaryJitter(t *testing.T) {
	const durationSeconds = int64(5 * 60 * 60)
	activeStartMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS + 30*1000
	correctedStartMS := quotaLifecycleBaseMS + 3*quotaLifecycleHourMS
	upgradeAtMS := activeStartMS + 2*quotaLifecycleHourMS
	service, path := newQuotaSnapshotTestServiceWithPath(t, upgradeAtMS+quotaLifecycleHourMS)

	active := quotaLifecycleFixedWindow("five-hour", "five_hour", activeStartMS, durationSeconds, 45)
	active.Source = "response_header"
	active.BoundaryAccuracy = "derived"
	writeQuotaLifecycleObservation(t, service, "complete", activeStartMS+quotaLifecycleHourMS, []WindowInput{active})
	initial := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if initial.CurrentCycle == nil {
		t.Fatalf("initial derived lifecycle = %#v", initial)
	}
	cycleID := initial.CurrentCycle.ID

	corrected := quotaLifecycleFixedWindow("five-hour", "five_hour", correctedStartMS, durationSeconds, 46)
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation(
			"complete", "api_query", "api-jitter-upgrade", "codex:quota-windows",
			upgradeAtMS, []WindowInput{corrected},
		),
	}}); err != nil {
		t.Fatalf("write jitter upgrade observation: %v", err)
	}

	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != cycleID || window.PreviousCycle != nil ||
		window.CurrentCycle.BoundaryAccuracy != "exact" {
		t.Fatalf("jitter-range accuracy upgrade was rejected: %#v", window)
	}
	if window.CurrentCycle.ScheduledStartMS == nil || *window.CurrentCycle.ScheduledStartMS != correctedStartMS ||
		window.CurrentCycle.ActualStartMS != correctedStartMS {
		t.Fatalf("jitter upgrade boundary = %#v", window.CurrentCycle)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open jitter-upgrade database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cycleCount int
	if err := db.QueryRow(`select count(*) from account_quota_cycles`).Scan(&cycleCount); err != nil {
		t.Fatalf("count jitter-upgrade cycles: %v", err)
	}
	if cycleCount != 1 {
		t.Fatalf("jitter-upgrade cycle count = %d, want 1", cycleCount)
	}
}

func TestQuotaLifecycleReclassifiesLegacyCodexSparkAllScope(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	legacy := quotaLifecycleFixedWindow(
		"legacy-codex-window",
		"weekly",
		quotaLifecycleBaseMS,
		7*24*60*60,
		0,
	)
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+quotaLifecycleHourMS,
		[]WindowInput{legacy},
	)
	rewriteQuotaLifecycleProviderWindowID(t, path, "legacy-codex-window", "fast-coding-weekly-0")

	scoped := quotaLifecycleFixedWindow(
		"spark-weekly-0",
		"weekly",
		quotaLifecycleBaseMS,
		7*24*60*60,
		0,
	)
	scoped.ModelScopeKind = "models"
	scoped.ModelIDs = []string{codexquota.SparkModelID}
	scoped.ProviderWindowAliases = []string{"fast-coding-weekly-0"}
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+2*quotaLifecycleHourMS,
		[]WindowInput{scoped},
	)

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query active reclassified Spark window: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
		t.Fatalf("active reclassified Spark windows = %#v", result)
	}
	active := result.Items[0].Windows[0]
	if active.ProviderWindowID != "spark-weekly-0" || active.ModelScopeKind != "models" ||
		len(active.ModelIDs) != 1 || active.ModelIDs[0] != codexquota.SparkModelID || active.Availability != "active" {
		t.Fatalf("active reclassified Spark window = %#v", active)
	}

	all, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{{
			RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		}},
		IncludeInactive: true,
	})
	if err != nil {
		t.Fatalf("query inactive reclassified Spark window: %v", err)
	}
	if len(all.Items) != 1 || len(all.Items[0].Windows) != 2 {
		t.Fatalf("all reclassified Spark windows = %#v", all)
	}
	var legacyInactive bool
	for _, window := range all.Items[0].Windows {
		if window.ModelScopeKind == "all" && window.Availability == "inactive" {
			legacyInactive = true
		}
	}
	if !legacyInactive {
		t.Fatalf("legacy Spark all-scope window was not retained as inactive: %#v", all.Items[0].Windows)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open reclassification database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var activationReason, cycleReason string
	if err := db.QueryRow(`select a.deactivation_reason
		from account_quota_window_activations a
		join account_quota_windows w on w.id = a.window_id
		where w.provider_window_id = 'fast-coding-weekly-0' and lower(trim(w.model_scope_kind)) = 'all'
		order by a.id desc limit 1`).Scan(&activationReason); err != nil {
		t.Fatalf("read Spark reclassification activation reason: %v", err)
	}
	if err := db.QueryRow(`select c.end_reason
		from account_quota_cycles c
		join account_quota_window_activations a on a.id = c.activation_id
		join account_quota_windows w on w.id = a.window_id
		where w.provider_window_id = 'fast-coding-weekly-0' and lower(trim(w.model_scope_kind)) = 'all'
		order by c.id desc limit 1`).Scan(&cycleReason); err != nil {
		t.Fatalf("read Spark reclassification cycle reason: %v", err)
	}
	if activationReason != "scope_reclassified" || cycleReason != "scope_reclassified" {
		t.Fatalf("Spark reclassification reasons = activation:%q cycle:%q", activationReason, cycleReason)
	}
}

func TestQuotaLifecycleReclassifiesLegacyCodexIncompleteFeatureAllScope(t *testing.T) {
	tests := []struct {
		name             string
		providerWindowID string
		scopeKey         string
	}{
		{name: "code review", providerWindowID: "code-review-weekly-0", scopeKey: codexquota.CodeReviewScopeKey},
		{name: "unknown additional feature", providerWindowID: "future-feature-weekly-0", scopeKey: "future_feature"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
			legacy := quotaLifecycleFixedWindow(
				"legacy-codex-window",
				"weekly",
				quotaLifecycleBaseMS,
				7*24*60*60,
				50,
			)
			unrelated := quotaLifecycleFixedWindow(
				"unrelated-feature-weekly-0",
				"weekly",
				quotaLifecycleBaseMS,
				7*24*60*60,
				25,
			)
			writeQuotaLifecycleObservation(
				t,
				service,
				"complete",
				quotaLifecycleBaseMS+quotaLifecycleHourMS,
				[]WindowInput{legacy, unrelated},
			)
			rewriteQuotaLifecycleProviderWindowID(t, path, "legacy-codex-window", test.providerWindowID)

			scoped := quotaLifecycleFixedWindow(
				test.providerWindowID,
				"weekly",
				quotaLifecycleBaseMS,
				7*24*60*60,
				0,
			)
			scoped.ModelScopeKind = "feature"
			scoped.ModelScopeKey = test.scopeKey
			writeQuotaLifecycleObservation(
				t,
				service,
				"partial",
				quotaLifecycleBaseMS+2*quotaLifecycleHourMS,
				[]WindowInput{scoped},
			)

			result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
				RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
			}}})
			if err != nil {
				t.Fatalf("query active reclassified feature window: %v", err)
			}
			if len(result.Items) != 1 || len(result.Items[0].Windows) != 2 {
				t.Fatalf("active reclassified feature windows = %#v", result)
			}
			var scopedActive, unrelatedActive bool
			for _, window := range result.Items[0].Windows {
				switch window.ProviderWindowID {
				case test.providerWindowID:
					scopedActive = window.ModelScopeKind == "feature" &&
						window.ModelScopeKey == test.scopeKey && window.Availability == "active"
				case "unrelated-feature-weekly-0":
					unrelatedActive = window.ModelScopeKind == "feature" &&
						window.ModelScopeKey == "unrelated_feature" && window.Availability == "active"
				}
			}
			if !scopedActive || !unrelatedActive {
				t.Fatalf("scoped/unrelated active windows = %#v", result.Items[0].Windows)
			}

			all, err := service.Query(context.Background(), QueryRequest{
				Accounts: []QueryAccount{{
					RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
				}},
				IncludeInactive: true,
			})
			if err != nil {
				t.Fatalf("query inactive reclassified feature window: %v", err)
			}
			if len(all.Items) != 1 || len(all.Items[0].Windows) != 3 {
				t.Fatalf("all reclassified feature windows = %#v", all)
			}
			var legacyInactive bool
			for _, window := range all.Items[0].Windows {
				if window.ProviderWindowID == test.providerWindowID &&
					window.ModelScopeKind == "all" && window.Availability == "inactive" {
					legacyInactive = true
				}
			}
			if !legacyInactive {
				t.Fatalf("legacy feature all-scope window was not retained as inactive: %#v", all.Items[0].Windows)
			}
		})
	}
}

func TestQuerySuppressesUnmigratedLegacyCodexSparkAllScope(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, 40_000)
	scoped := quotaLifecycleFixedWindow(
		"spark-weekly-0",
		"weekly",
		10_000,
		7*24*60*60,
		0,
	)
	scoped.ModelScopeKind = "models"
	scoped.ModelIDs = []string{codexquota.SparkModelID}
	writeQuotaLifecycleObservation(t, service, "partial", 20_000, []WindowInput{scoped})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open unmigrated quota database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var accountKey string
	if err := db.QueryRow(`select account_key from account_quota_snapshots limit 1`).Scan(&accountKey); err != nil {
		t.Fatalf("read quota account key: %v", err)
	}
	if _, err := db.Exec(`insert into account_quota_snapshots (
		account_key, provider, provider_window_id, window_kind, window_mode,
		model_scope_kind, source, source_observation_id, observed_at_ms,
		boundary_accuracy, used_percent, remaining_percent, created_at_ms
	) values (?, 'codex', 'fast-coding-weekly-0', 'weekly', 'unknown', 'all',
		'inspection', 'legacy-unmigrated', 30_000, 'unknown', 99, 1, 30_000)`, accountKey); err != nil {
		t.Fatalf("insert unmigrated Spark snapshot: %v", err)
	}

	result, err := service.Query(context.Background(), QueryRequest{Accounts: []QueryAccount{{
		RowKey: "row-unmigrated", Provider: "codex", Account: quotaSnapshotTestAccount(),
	}}})
	if err != nil {
		t.Fatalf("query unmigrated Spark snapshots: %v", err)
	}
	if len(result.Items) != 1 || len(result.Items[0].Windows) != 1 {
		t.Fatalf("unmigrated Spark snapshots were duplicated: %#v", result)
	}
	window := result.Items[0].Windows[0]
	if window.ProviderWindowID != "spark-weekly-0" || window.ModelScopeKind != "models" ||
		len(window.ModelIDs) != 1 || window.ModelIDs[0] != codexquota.SparkModelID ||
		window.UsedPercent == nil || *window.UsedPercent != 0 {
		t.Fatalf("unmigrated Spark snapshot replaced scoped evidence: %#v", window)
	}
}

func TestQuotaLifecycleMigratesLegacyCodexMainAllScopeInPlace(t *testing.T) {
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
	legacy := quotaLifecycleFixedWindow(
		"weekly",
		"weekly",
		quotaLifecycleBaseMS,
		7*24*60*60,
		36,
	)
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+quotaLifecycleHourMS,
		[]WindowInput{legacy},
	)
	legacyWindow := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if legacyWindow.LogicalWindowID == 0 {
		t.Fatalf("legacy main logical window = %#v", legacyWindow)
	}

	scoped := quotaLifecycleFixedWindow(
		"weekly",
		"weekly",
		quotaLifecycleBaseMS,
		7*24*60*60,
		36,
	)
	scoped.ModelScopeKind = "family"
	scoped.ModelScopeKey = codexquota.MainScopeKey
	writeQuotaLifecycleObservation(
		t,
		service,
		"complete",
		quotaLifecycleBaseMS+2*quotaLifecycleHourMS,
		[]WindowInput{scoped},
	)

	windows := queryQuotaLifecycleWindows(t, service, false)
	window, ok := windows["weekly"]
	if !ok || window.ModelScopeKind != "family" || window.ModelScopeKey != codexquota.MainScopeKey ||
		window.Availability != "active" || window.LogicalWindowID == 0 || window.CurrentCycle == nil {
		t.Fatalf("main window was not migrated in place: %#v", windows)
	}
	if window.LogicalWindowID != legacyWindow.LogicalWindowID {
		t.Fatalf("main logical window changed from %d to %d", legacyWindow.LogicalWindowID, window.LogicalWindowID)
	}
	if window.CurrentCycle.ActualStartMS != quotaLifecycleBaseMS {
		t.Fatalf("main cycle start changed during migration: %#v", window.CurrentCycle)
	}

	all := queryQuotaLifecycleWindows(t, service, true)
	if len(all) != 1 {
		t.Fatalf("main migration created duplicate logical windows: %#v", all)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open main migration database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var storedKind, storedKey string
	if err := db.QueryRow(`select model_scope_kind, coalesce(model_scope_key, '')
		from account_quota_windows where id = ?`, window.LogicalWindowID).Scan(&storedKind, &storedKey); err != nil {
		t.Fatalf("read stored main lifecycle scope: %v", err)
	}
	if storedKind != "all" || storedKey != "" {
		t.Fatalf("stored main lifecycle scope = %q/%q, want legacy all identity", storedKind, storedKey)
	}
}

func TestQuotaLifecycleReconcilesLegacyCodexPrimaryAndSecondaryAliases(t *testing.T) {
	tests := []struct {
		name       string
		legacyID   string
		currentID  string
		windowKind string
		duration   int64
	}{
		{name: "primary to five hour", legacyID: "primary", currentID: "five-hour", windowKind: "five_hour", duration: 5 * 60 * 60},
		{name: "secondary to weekly", legacyID: "secondary", currentID: "weekly", windowKind: "weekly", duration: 7 * 24 * 60 * 60},
		{name: "secondary to team monthly", legacyID: "secondary", currentID: "monthly", windowKind: "monthly", duration: 30 * 24 * 60 * 60},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, quotaLifecycleBaseMS+quotaLifecycleDayMS)
			legacy := quotaLifecycleFixedWindow(
				test.legacyID,
				test.windowKind,
				quotaLifecycleBaseMS,
				test.duration,
				40,
			)
			writeQuotaLifecycleObservation(
				t,
				service,
				"complete",
				quotaLifecycleBaseMS+quotaLifecycleHourMS,
				[]WindowInput{legacy},
			)

			scoped := quotaLifecycleFixedWindow(
				test.currentID,
				test.windowKind,
				quotaLifecycleBaseMS,
				test.duration,
				35,
			)
			scoped.ModelScopeKind = "family"
			scoped.ModelScopeKey = codexquota.MainScopeKey
			writeQuotaLifecycleObservation(
				t,
				service,
				"complete",
				quotaLifecycleBaseMS+2*quotaLifecycleHourMS,
				[]WindowInput{scoped},
			)

			active := queryQuotaLifecycleWindows(t, service, false)
			if len(active) != 1 {
				t.Fatalf("legacy %s produced duplicate active windows: %#v", test.legacyID, active)
			}
			for _, window := range active {
				if window.ModelScopeKind != "family" || window.ModelScopeKey != codexquota.MainScopeKey {
					t.Fatalf("legacy %s active scope = %#v", test.legacyID, window)
				}
			}

			all := queryQuotaLifecycleWindows(t, service, true)
			if len(all) != 1 {
				t.Fatalf("legacy %s produced duplicate lifecycle windows: %#v", test.legacyID, all)
			}
		})
	}
}

func quotaLifecycleFixedWindow(id, kind string, startMS, durationSeconds int64, usedPercent float64) WindowInput {
	endMS := startMS + durationSeconds*1000
	return WindowInput{
		ProviderWindowID: id,
		WindowKind:       kind,
		WindowMode:       "fixed",
		ModelScopeKind:   "all",
		Source:           "inspection",
		BoundaryAccuracy: "exact",
		CycleStartMS:     &startMS,
		CycleEndMS:       &endMS,
		DurationSeconds:  &durationSeconds,
		UsedPercent:      &usedPercent,
	}
}

func writeQuotaLifecycleObservation(t *testing.T, service *Service, inventoryMode string, observedAtMS int64, windows []WindowInput) {
	t.Helper()
	_, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntry(inventoryMode, observedAtMS, windows),
	}})
	if err != nil {
		t.Fatalf("write %s quota lifecycle observation at %d: %v", inventoryMode, observedAtMS, err)
	}
}

func rewriteQuotaLifecycleProviderWindowID(t *testing.T, path, from, to string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy quota database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	legacyScopeFingerprint := quotasnapshotrepo.ScopeFingerprint("all", "", nil)
	if _, err := db.Exec(`update account_quota_windows set
		provider_window_id = ?, model_scope_kind = 'all', model_scope_key = '',
		model_ids_json = '', scope_fingerprint = ? where provider_window_id = ?`, to, legacyScopeFingerprint, from); err != nil {
		t.Fatalf("rewrite legacy quota window state: %v", err)
	}
	if _, err := db.Exec(`update account_quota_snapshots set
		provider_window_id = ?, model_scope_kind = 'all', model_scope_key = '',
		model_ids_json = '', scope_fingerprint = ? where provider_window_id = ?`, to, legacyScopeFingerprint, from); err != nil {
		t.Fatalf("rewrite legacy quota snapshot: %v", err)
	}
}

func quotaLifecycleWriteEntry(inventoryMode string, observedAtMS int64, windows []WindowInput) WriteEntry {
	windows = append([]WindowInput(nil), windows...)
	source := "inspection"
	if len(windows) > 0 && strings.TrimSpace(windows[0].Source) != "" {
		source = windows[0].Source
	}
	sourceObservationID := fmt.Sprintf("observation-%d", observedAtMS)
	for index := range windows {
		windows[index].ObservedAtMS = observedAtMS
		windows[index].SourceObservationID = sourceObservationID
	}
	return WriteEntry{
		RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Observation: &ObservationInput{
			Source: source, SourceObservationID: sourceObservationID,
			ObservedAtMS: observedAtMS, InventoryScopeKey: "codex:quota-windows", InventoryMode: inventoryMode,
		},
		Windows: windows,
	}
}

func quotaLifecycleWriteEntryWithObservation(
	inventoryMode string,
	source string,
	sourceObservationID string,
	inventoryScopeKey string,
	observedAtMS int64,
	windows []WindowInput,
) WriteEntry {
	windows = append([]WindowInput(nil), windows...)
	for index := range windows {
		windows[index].Source = source
		windows[index].SourceObservationID = sourceObservationID
		windows[index].ObservedAtMS = observedAtMS
	}
	return WriteEntry{
		RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount(),
		Observation: &ObservationInput{
			Source: source, SourceObservationID: sourceObservationID,
			ObservedAtMS: observedAtMS, InventoryScopeKey: inventoryScopeKey, InventoryMode: inventoryMode,
		},
		Windows: windows,
	}
}

func queryQuotaLifecycleWindows(t *testing.T, service *Service, includeInactive bool) map[string]Window {
	t.Helper()
	result, err := service.Query(context.Background(), QueryRequest{
		Accounts:        []QueryAccount{{RowKey: "row-lifecycle", Provider: "codex", Account: quotaSnapshotTestAccount()}},
		IncludeInactive: includeInactive,
	})
	if err != nil {
		t.Fatalf("query quota lifecycle: %v", err)
	}
	if len(result.Items) != 1 {
		t.Fatalf("quota lifecycle items = %#v", result.Items)
	}
	windows := make(map[string]Window, len(result.Items[0].Windows))
	for _, window := range result.Items[0].Windows {
		windows[window.ProviderWindowID] = window
	}
	return windows
}

func TestDevinQuotaSnapshotLifecycle(t *testing.T) {
	var (
		baseMS         = int64(1_780_000_000_000)
		dailyDuration  = int64(86400)
		weeklyDuration = int64(604800)
	)
	service := newQuotaSnapshotTestService(t, baseMS+2*3600*1000)
	devinAccount := AccountTarget{
		AuthFileSnapshot:     "devin.json",
		AuthProviderSnapshot: "devin",
		AuthIndex:            "auth-devin-1",
		AccountSnapshot:      "devin-user@example.com",
	}

	dailyEndMS := baseMS + dailyDuration*1000
	weeklyEndMS := baseMS + weeklyDuration*1000
	dailyUsed1 := 20.0
	weeklyUsed1 := 40.0
	obs1AtMS := baseMS + 3600*1000

	// 1. Initial write with Devin Daily and Weekly windows under complete observation
	entry1 := WriteEntry{
		RowKey:   "row-devin",
		Provider: "devin",
		Account:  devinAccount,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "devin-obs-1",
			ObservedAtMS:        obs1AtMS,
			InventoryScopeKey:   "devin:quota-windows",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "devin:daily",
				WindowKind:       "daily",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     obs1AtMS,
				BoundaryAccuracy: "exact",
				CycleStartMS:     &baseMS,
				CycleEndMS:       &dailyEndMS,
				DurationSeconds:  &dailyDuration,
				UsedPercent:      &dailyUsed1,
			},
			{
				ProviderWindowID: "devin:weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     obs1AtMS,
				BoundaryAccuracy: "exact",
				CycleStartMS:     &baseMS,
				CycleEndMS:       &weeklyEndMS,
				DurationSeconds:  &weeklyDuration,
				UsedPercent:      &weeklyUsed1,
			},
		},
	}

	writeRes1, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry1}})
	if err != nil {
		t.Fatalf("devin snapshot write 1 failed: %v", err)
	}
	if len(writeRes1.Items) != 1 || writeRes1.Items[0].InsertedCount != 2 {
		t.Fatalf("unexpected write 1 result: %+v", writeRes1)
	}

	// Query after first observation
	queryRes1, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{
			{
				RowKey:   "row-devin",
				Provider: "devin",
				Account:  devinAccount,
			},
		},
	})
	if err != nil {
		t.Fatalf("devin snapshot query 1 failed: %v", err)
	}
	if len(queryRes1.Items) != 1 || len(queryRes1.Items[0].Windows) != 2 {
		t.Fatalf("unexpected query 1 windows count: %#v", queryRes1.Items)
	}

	windows1 := make(map[string]Window)
	for _, w := range queryRes1.Items[0].Windows {
		windows1[w.ProviderWindowID] = w
	}

	daily1, ok := windows1["devin:daily"]
	if !ok {
		t.Fatalf("devin:daily window missing in query 1")
	}
	if daily1.WindowMode != "fixed" || daily1.WindowKind != "daily" || daily1.DurationSeconds == nil || *daily1.DurationSeconds != dailyDuration {
		t.Fatalf("devin:daily window properties invalid: %#v", daily1)
	}
	if daily1.CurrentCycle == nil || daily1.CurrentCycle.ActualStartMS != baseMS || daily1.CurrentCycle.ScheduledEndMS == nil || *daily1.CurrentCycle.ScheduledEndMS != dailyEndMS {
		t.Fatalf("devin:daily current cycle 1 invalid: %#v", daily1.CurrentCycle)
	}
	if daily1.PreviousCycle != nil {
		t.Fatalf("devin:daily previous cycle 1 should be nil, got: %#v", daily1.PreviousCycle)
	}

	weekly1, ok := windows1["devin:weekly"]
	if !ok {
		t.Fatalf("devin:weekly window missing in query 1")
	}
	if weekly1.WindowMode != "fixed" || weekly1.WindowKind != "weekly" || weekly1.DurationSeconds == nil || *weekly1.DurationSeconds != weeklyDuration {
		t.Fatalf("devin:weekly window properties invalid: %#v", weekly1)
	}
	if weekly1.CurrentCycle == nil || weekly1.CurrentCycle.ActualStartMS != baseMS || weekly1.CurrentCycle.ScheduledEndMS == nil || *weekly1.CurrentCycle.ScheduledEndMS != weeklyEndMS {
		t.Fatalf("devin:weekly current cycle 1 invalid: %#v", weekly1.CurrentCycle)
	}
	if weekly1.PreviousCycle != nil {
		t.Fatalf("devin:weekly previous cycle 1 should be nil, got: %#v", weekly1.PreviousCycle)
	}

	// 2. Second observation: daily cycle rollover
	secondDailyStartMS := dailyEndMS
	secondDailyEndMS := secondDailyStartMS + dailyDuration*1000
	obs2AtMS := secondDailyStartMS + 1800*1000
	service.now = func() time.Time { return time.UnixMilli(obs2AtMS) }

	dailyUsed2 := 5.0
	weeklyUsed2 := 45.0

	entry2 := WriteEntry{
		RowKey:   "row-devin",
		Provider: "devin",
		Account:  devinAccount,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "devin-obs-2",
			ObservedAtMS:        obs2AtMS,
			InventoryScopeKey:   "devin:quota-windows",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "devin:daily",
				WindowKind:       "daily",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     obs2AtMS,
				BoundaryAccuracy: "exact",
				CycleStartMS:     &secondDailyStartMS,
				CycleEndMS:       &secondDailyEndMS,
				DurationSeconds:  &dailyDuration,
				UsedPercent:      &dailyUsed2,
			},
			{
				ProviderWindowID: "devin:weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     obs2AtMS,
				BoundaryAccuracy: "exact",
				CycleStartMS:     &baseMS,
				CycleEndMS:       &weeklyEndMS,
				DurationSeconds:  &weeklyDuration,
				UsedPercent:      &weeklyUsed2,
			},
		},
	}

	writeRes2, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{entry2}})
	if err != nil {
		t.Fatalf("devin snapshot write 2 failed: %v", err)
	}
	if len(writeRes2.Items) != 1 || writeRes2.Items[0].InsertedCount != 2 {
		t.Fatalf("unexpected write 2 result: %+v", writeRes2)
	}

	// Query after cycle rollover
	queryRes2, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{
			{
				RowKey:   "row-devin",
				Provider: "devin",
				Account:  devinAccount,
			},
		},
	})
	if err != nil {
		t.Fatalf("devin snapshot query 2 failed: %v", err)
	}

	windows2 := make(map[string]Window)
	for _, w := range queryRes2.Items[0].Windows {
		windows2[w.ProviderWindowID] = w
	}

	daily2 := windows2["devin:daily"]
	if daily2.CurrentCycle == nil || daily2.CurrentCycle.ActualStartMS != secondDailyStartMS || daily2.CurrentCycle.ScheduledEndMS == nil || *daily2.CurrentCycle.ScheduledEndMS != secondDailyEndMS {
		t.Fatalf("devin:daily new current cycle invalid: %#v", daily2.CurrentCycle)
	}
	if daily2.PreviousCycle == nil {
		t.Fatalf("devin:daily expected previous cycle after rollover, got nil")
	}
	if daily2.PreviousCycle.ActualStartMS != baseMS || daily2.PreviousCycle.ActualEndMS == nil || *daily2.PreviousCycle.ActualEndMS != dailyEndMS {
		t.Fatalf("devin:daily previous cycle boundaries invalid: %#v", daily2.PreviousCycle)
	}
	if daily2.PreviousCycle.EndReason != "scheduled" {
		t.Fatalf("devin:daily previous cycle end reason = %q, want scheduled", daily2.PreviousCycle.EndReason)
	}
	if daily2.PreviousCycle.DurationSeconds == nil || *daily2.PreviousCycle.DurationSeconds != dailyDuration {
		t.Fatalf("devin:daily previous cycle duration invalid: %#v", daily2.PreviousCycle.DurationSeconds)
	}

	weekly2 := windows2["devin:weekly"]
	if weekly2.CurrentCycle == nil || weekly2.CurrentCycle.ActualStartMS != baseMS || weekly2.CurrentCycle.ScheduledEndMS == nil || *weekly2.CurrentCycle.ScheduledEndMS != weeklyEndMS {
		t.Fatalf("devin:weekly current cycle should remain active: %#v", weekly2.CurrentCycle)
	}
	if weekly2.PreviousCycle != nil {
		t.Fatalf("devin:weekly previous cycle should still be nil: %#v", weekly2.PreviousCycle)
	}
}

func TestQuotaSnapshotMetaWindowLifecycle(t *testing.T) {
	baseMS := int64(1_773_000_000_000)
	service := newQuotaSnapshotTestService(t, baseMS)

	metaAccount := AccountTarget{
		AuthFileSnapshot:     "meta.json",
		AuthProviderSnapshot: "meta",
		AuthIndex:            "auth-meta-1",
		AccountSnapshot:      "meta-user@example.com",
	}

	windowDuration := int64(18000)
	windowEndMS := baseMS + (windowDuration * 1000)
	weeklyEndMS := baseMS + (7 * 24 * 3600 * 1000)
	usedWindow := 25.0
	usedWeekly := 10.0

	entry := WriteEntry{
		RowKey:   "row-meta",
		Provider: "meta",
		Account:  metaAccount,
		Observation: &ObservationInput{
			Source:              "api_query",
			SourceObservationID: "meta-obs-1",
			ObservedAtMS:        baseMS,
			InventoryScopeKey:   "meta:quota-windows",
			InventoryMode:       "complete",
		},
		Windows: []WindowInput{
			{
				ProviderWindowID: "meta:window",
				WindowKind:       "window",
				WindowMode:       "fixed",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "exact",
				CycleStartMS:     &baseMS,
				CycleEndMS:       &windowEndMS,
				DurationSeconds:  &windowDuration,
				UsedPercent:      &usedWindow,
			},
			{
				ProviderWindowID: "meta:weekly",
				WindowKind:       "weekly",
				WindowMode:       "unknown",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "exact",
				CycleEndMS:       &weeklyEndMS,
				UsedPercent:      &usedWeekly,
			},
		},
	}

	res, err := service.Write(context.Background(), WriteRequest{
		Entries: []WriteEntry{entry},
	})
	if err != nil {
		t.Fatalf("meta snapshot write failed: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].InsertedCount != 2 {
		t.Fatalf("meta write counts = %+v, want 1 item with 2 snapshots", res)
	}

	queryRes, err := service.Query(context.Background(), QueryRequest{
		Accounts: []QueryAccount{
			{
				RowKey:   "row-meta",
				Provider: "meta",
				Account:  metaAccount,
			},
		},
	})
	if err != nil {
		t.Fatalf("meta snapshot query failed: %v", err)
	}
	if len(queryRes.Items) != 1 || len(queryRes.Items[0].Windows) != 2 {
		t.Fatalf("unexpected query windows count: %#v", queryRes.Items)
	}

	windows := map[string]Window{}
	for _, w := range queryRes.Items[0].Windows {
		windows[w.ProviderWindowID] = w
	}

	w1, ok := windows["meta:window"]
	if !ok {
		t.Fatalf("meta:window missing in query")
	}
	if w1.UsedPercent == nil || *w1.UsedPercent != usedWindow || w1.WindowMode != "fixed" {
		t.Fatalf("meta:window properties invalid: %#v", w1)
	}

	w2, ok := windows["meta:weekly"]
	if !ok {
		t.Fatalf("meta:weekly missing in query")
	}
	if w2.UsedPercent == nil || *w2.UsedPercent != usedWeekly || w2.WindowMode != "unknown" {
		t.Fatalf("meta:weekly properties invalid: %#v", w2)
	}

	// Reject invalid and reserved sentinel providers
	for _, rejectedProvider := range []string{"", "   ", "unknown", "summary", "generic", "all", "bad/provider"} {
		invalidEntry := entry
		invalidEntry.Provider = rejectedProvider
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{invalidEntry},
		}); err == nil {
			t.Fatalf("expected provider %q to be rejected", rejectedProvider)
		}
	}
}

func TestQuotaSnapshotCustomPluginProviderRoundTripAndValidation(t *testing.T) {
	baseMS := int64(1_773_100_000_000)
	service := newQuotaSnapshotTestService(t, baseMS)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "github-copilot-main.json",
		AuthProviderSnapshot: "github-copilot",
		AuthIndex:            "auth-copilot-1",
		AccountSnapshot:      "dev@example.com",
	}
	duration5h := int64(5 * 3600)
	cycleEnd5h := baseMS + duration5h*1000
	used5h := 25.0
	remaining5h := 75.0
	remainingMonthly := 60.0
	usedMonthly := 40.0
	balanceValue := 12.5

	// Underscores and uppercase normalize to compliant lowercase hyphenated keys.
	writeRes, err := service.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-copilot",
			Provider: "GitHub_Copilot",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "copilot-obs-1",
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   "generic-plugin:github-copilot-quota",
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{
				{
					ProviderWindowID: "generic:bucket:chat:5h",
					WindowKind:       "5h",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "Chat",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "derived",
					CycleEndMS:       &cycleEnd5h,
					DurationSeconds:  &duration5h,
					UsedPercent:      &used5h,
					RemainingPercent: &remaining5h,
					PlanType:         "pro",
				},
				{
					ProviderWindowID: "generic:bucket:default:monthly",
					WindowKind:       "monthly",
					WindowMode:       "unknown",
					ModelScopeKind:   "all",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "unknown",
					UsedPercent:      &usedMonthly,
					RemainingPercent: &remainingMonthly,
					PlanType:         "pro",
				},
				{
					ProviderWindowID: "generic:summary:balance",
					WindowKind:       "summary",
					WindowMode:       "non_window",
					ModelScopeKind:   "feature",
					ModelScopeKey:    "Balance",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "unknown",
					UsedValue:        &balanceValue,
					QuotaUnit:        "currency:USD",
					PlanType:         "pro",
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("custom plugin provider write failed: %v", err)
	}
	if len(writeRes.Items) != 1 || writeRes.Items[0].Provider != "github-copilot" || writeRes.Items[0].InsertedCount != 3 {
		t.Fatalf("write response = %+v", writeRes)
	}

	queryRes, err := service.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-copilot",
			Provider: "github-copilot",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("custom plugin provider query failed: %v", err)
	}
	if len(queryRes.Items) != 1 || queryRes.Items[0].Provider != "github-copilot" || len(queryRes.Items[0].Windows) != 3 {
		t.Fatalf("query response = %#v", queryRes)
	}
	byID := make(map[string]Window, 3)
	for _, w := range queryRes.Items[0].Windows {
		byID[w.ProviderWindowID] = w
		if len(w.ProviderWindowAliases) != 0 {
			t.Fatalf("non-codex window %q unexpectedly received aliases: %#v", w.ProviderWindowID, w.ProviderWindowAliases)
		}
	}

	bucketFixed := byID["generic:bucket:chat:5h"]
	if bucketFixed.WindowMode != "fixed" || bucketFixed.ModelScopeKind != "family" || bucketFixed.ModelScopeKey != "Chat" ||
		bucketFixed.RemainingPercent == nil || *bucketFixed.RemainingPercent != remaining5h ||
		bucketFixed.UsedPercent == nil || *bucketFixed.UsedPercent != used5h ||
		bucketFixed.CycleEndMS == nil || *bucketFixed.CycleEndMS != cycleEnd5h ||
		bucketFixed.PlanType != "pro" || bucketFixed.Availability != "active" || bucketFixed.Stale {
		t.Fatalf("fixed bucket = %#v", bucketFixed)
	}

	bucketUnknown := byID["generic:bucket:default:monthly"]
	if bucketUnknown.WindowMode != "unknown" || bucketUnknown.ModelScopeKind != "all" ||
		bucketUnknown.RemainingPercent == nil || *bucketUnknown.RemainingPercent != remainingMonthly ||
		bucketUnknown.PlanType != "pro" || bucketUnknown.Availability != "active" {
		t.Fatalf("unknown bucket = %#v", bucketUnknown)
	}

	summary := byID["generic:summary:balance"]
	if summary.WindowKind != "summary" || summary.WindowMode != "non_window" ||
		summary.BoundaryAccuracy != "unknown" || summary.ModelScopeKind != "feature" || summary.ModelScopeKey != "Balance" ||
		summary.UsedValue == nil || *summary.UsedValue != balanceValue || summary.LimitValue != nil ||
		summary.QuotaUnit != "currency:USD" || summary.PlanType != "pro" ||
		summary.Availability != "active" || summary.CurrentCycle != nil {
		t.Fatalf("summary metric = %#v", summary)
	}

	// Additional compliant plugin provider keys (dotted, 64-char max) succeed.
	maxProvider := strings.Repeat("p", 64)
	for _, validProvider := range []string{"workbuddy", "acme.quota-v2", maxProvider} {
		if !isValidProvider(validProvider) {
			t.Fatalf("isValidProvider(%q) = false, want true", validProvider)
		}
	}
	if isValidProvider("UPPER") {
		t.Fatal("isValidProvider must reject uppercase characters when not normalized")
	}

	// Negative provider validation on both Write and Query.
	for _, badProvider := range []string{
		"",
		"   ",
		"summary",
		"SUMMARY",
		"generic",
		"unknown",
		"all",
		"bad/provider",
		"bad provider",
		".leading-dot",
		"-leading-dash",
		"_leading_underscore",
		"bad:colon",
		"bad\nline",
		strings.Repeat("p", 65),
	} {
		if _, err := service.Write(ctx, WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "bad-row",
				Provider: badProvider,
				Account:  account,
				Windows: []WindowInput{{
					ProviderWindowID: "generic:summary:balance",
					WindowKind:       "summary",
					WindowMode:       "non_window",
					ModelScopeKind:   "feature",
					ModelScopeKey:    "Balance",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "unknown",
					UsedValue:        &balanceValue,
				}},
			}},
		}); err == nil {
			t.Fatalf("Write(%q) succeeded, want validation error", badProvider)
		}
		if _, err := service.Query(ctx, QueryRequest{
			Accounts: []QueryAccount{{
				RowKey:   "bad-row",
				Provider: badProvider,
				Account:  account,
			}},
		}); err == nil {
			t.Fatalf("Query(%q) succeeded, want validation error", badProvider)
		}
	}
}

func TestCustomProviderZeroHeaderWindowRemainsVisible(t *testing.T) {
	baseMS := int64(1_773_200_000_000)
	service := newQuotaSnapshotTestService(t, baseMS)
	ctx := context.Background()

	usedZero := 0.0
	remainingFull := 100.0
	customAccount := AccountTarget{
		AuthFileSnapshot:     "workbuddy-header.json",
		AuthProviderSnapshot: "workbuddy",
		AuthIndex:            "auth-workbuddy-header",
		AccountSnapshot:      "wb@example.com",
	}
	if _, err := service.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-workbuddy-header",
			Provider: "workbuddy",
			Account:  customAccount,
			Windows: []WindowInput{{
				ProviderWindowID: "weekly",
				WindowKind:       "weekly",
				WindowMode:       "unknown",
				ModelScopeKind:   "all",
				Source:           "response_header",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "unknown",
				UsedPercent:      &usedZero,
				RemainingPercent: &remainingFull,
			}},
		}},
	}); err != nil {
		t.Fatalf("Write custom zero header window: %v", err)
	}

	customRes, err := service.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-workbuddy-header",
			Provider: "workbuddy",
			Account:  customAccount,
		}},
	})
	if err != nil {
		t.Fatalf("Query custom zero header window: %v", err)
	}
	if len(customRes.Items) != 1 || len(customRes.Items[0].Windows) != 1 {
		t.Fatalf("custom provider zero header window unexpectedly suppressed: %#v", customRes.Items)
	}
	if got := customRes.Items[0].Windows[0]; got.ProviderWindowID != "weekly" || got.Source != "response_header" {
		t.Fatalf("custom window = %#v, want weekly response_header", got)
	}

	// Codex still suppresses legacy zero-only header placeholders.
	codexAccount := AccountTarget{
		AuthFileSnapshot:     "codex-header.json",
		AuthProviderSnapshot: "codex",
		AuthIndex:            "auth-codex-header",
		AccountSnapshot:      "codex@example.com",
	}
	if _, err := service.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-codex-header",
			Provider: "codex",
			Account:  codexAccount,
			Windows: []WindowInput{{
				ProviderWindowID: "weekly",
				WindowKind:       "weekly",
				WindowMode:       "unknown",
				ModelScopeKind:   "all",
				Source:           "response_header",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "unknown",
				UsedPercent:      &usedZero,
				RemainingPercent: &remainingFull,
			}},
		}},
	}); err != nil {
		t.Fatalf("Write codex zero header placeholder: %v", err)
	}
	codexRes, err := service.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-codex-header",
			Provider: "codex",
			Account:  codexAccount,
		}},
	})
	if err != nil {
		t.Fatalf("Query codex zero header placeholder: %v", err)
	}
	if len(codexRes.Items) != 1 || len(codexRes.Items[0].Windows) != 0 {
		t.Fatalf("codex zero-only header placeholder remained visible: %#v", codexRes.Items)
	}
}

func TestCustomPluginSignedSummaryAndUnknownResetBoundaryRoundTrip(t *testing.T) {
	baseMS := int64(1_773_300_000_000)
	service := newQuotaSnapshotTestService(t, baseMS)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "workbuddy-signed.json",
		AuthProviderSnapshot: "workbuddy",
		AuthIndex:            "auth-workbuddy-signed",
		AccountSnapshot:      "billing@example.com",
	}
	monthlyEndMS := baseMS + 15*24*3600*1000
	usedMonthly := 20.0
	remainingMonthly := 80.0
	negativeBalance := -5.25
	positiveCredits := 320.0

	if _, err := service.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-workbuddy-signed",
			Provider: "workbuddy",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "wb-obs-signed-1",
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   "generic-plugin:workbuddy-quota",
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{
				{
					ProviderWindowID: "generic:bucket:Billing:monthly",
					WindowKind:       "monthly",
					WindowMode:       "unknown",
					ModelScopeKind:   "family",
					ModelScopeKey:    "Billing",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "exact",
					CycleEndMS:       &monthlyEndMS,
					UsedPercent:      &usedMonthly,
					RemainingPercent: &remainingMonthly,
					PlanType:         "WorkBuddy Pro",
				},
				{
					ProviderWindowID: "generic:summary:balance",
					WindowKind:       "summary",
					WindowMode:       "non_window",
					ModelScopeKind:   "feature",
					ModelScopeKey:    "Balance",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "unknown",
					UsedValue:        &negativeBalance,
					QuotaUnit:        "currency:USD",
					PlanType:         "WorkBuddy Pro",
				},
				{
					ProviderWindowID: "generic:summary:credits",
					WindowKind:       "summary",
					WindowMode:       "non_window",
					ModelScopeKind:   "feature",
					ModelScopeKey:    "Credits",
					Source:           "api_query",
					ObservedAtMS:     baseMS,
					BoundaryAccuracy: "unknown",
					UsedValue:        &positiveCredits,
					QuotaUnit:        "credits",
					PlanType:         "WorkBuddy Pro",
				},
			},
		}},
	}); err != nil {
		t.Fatalf("Write signed summary + unknown monthly reset boundary: %v", err)
	}

	res, err := service.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-workbuddy-signed",
			Provider: "workbuddy",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query signed summary + unknown monthly reset boundary: %v", err)
	}
	if len(res.Items) != 1 || len(res.Items[0].Windows) != 3 {
		t.Fatalf("Query items = %#v, want 3 windows", res.Items)
	}
	byID := make(map[string]Window, len(res.Items[0].Windows))
	for _, w := range res.Items[0].Windows {
		byID[w.ProviderWindowID] = w
	}
	if w, ok := byID["generic:bucket:Billing:monthly"]; !ok || w.WindowMode != "unknown" || w.BoundaryAccuracy != "exact" || w.CycleEndMS == nil || *w.CycleEndMS != monthlyEndMS {
		t.Fatalf("monthly window = %#v, want unknown+exact with cycle_end_ms=%d", w, monthlyEndMS)
	}
	if w, ok := byID["generic:summary:balance"]; !ok || w.UsedValue == nil || *w.UsedValue != negativeBalance || w.LimitValue != nil || w.QuotaUnit != "currency:USD" {
		t.Fatalf("balance summary = %#v, want used_value=%v currency:USD", w, negativeBalance)
	}
	if w, ok := byID["generic:summary:credits"]; !ok || w.UsedValue == nil || *w.UsedValue != positiveCredits {
		t.Fatalf("credits summary = %#v, want used_value=%v", w, positiveCredits)
	}

	// Negative used_value remains rejected on bounded or non-summary windows.
	limitVal := 100.0
	for _, tc := range []struct {
		name   string
		window WindowInput
	}{
		{
			name: "summary with limit_value",
			window: WindowInput{
				ProviderWindowID: "generic:summary:bounded",
				WindowKind:       "summary",
				WindowMode:       "non_window",
				ModelScopeKind:   "feature",
				ModelScopeKey:    "Bounded",
				Source:           "api_query",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "unknown",
				UsedValue:        &negativeBalance,
				LimitValue:       &limitVal,
			},
		},
		{
			name: "unknown window mode",
			window: WindowInput{
				ProviderWindowID: "generic:bucket:Billing:other",
				WindowKind:       "monthly",
				WindowMode:       "unknown",
				ModelScopeKind:   "all",
				Source:           "api_query",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "unknown",
				UsedValue:        &negativeBalance,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := service.Write(ctx, WriteRequest{
				Entries: []WriteEntry{{
					RowKey:   "row-neg-bad",
					Provider: "workbuddy",
					Account:  account,
					Windows:  []WindowInput{tc.window},
				}},
			}); err == nil {
				t.Fatalf("Write(%s) succeeded, want negative used_value rejection", tc.name)
			}
		})
	}
}

func TestCustomPluginWindowLabelRoundTripIndependentOfProviderWindowID(t *testing.T) {
	baseMS := int64(1_773_400_000_000)
	service := newQuotaSnapshotTestService(t, baseMS)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "workbuddy-label.json",
		AuthProviderSnapshot: "workbuddy",
		AuthIndex:            "auth-workbuddy-label",
		AccountSnapshot:      "label@example.com",
	}
	used := 25.0
	remaining := 75.0
	if _, err := service.Write(ctx, WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-label",
			Provider: "workbuddy",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "wb-label-1",
				ObservedAtMS:        baseMS,
				InventoryScopeKey:   "generic-plugin:workbuddy-quota",
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "generic:bucket:id=grp%3A1:id=bkt%231",
				WindowLabel:      "Monthly Fast Lane",
				WindowKind:       "monthly",
				WindowMode:       "unknown",
				ModelScopeKind:   "family",
				ModelScopeKey:    "A B",
				Source:           "api_query",
				ObservedAtMS:     baseMS,
				BoundaryAccuracy: "unknown",
				UsedPercent:      &used,
				RemainingPercent: &remaining,
			}},
		}},
	}); err != nil {
		t.Fatalf("Write explicit-id window with window_label: %v", err)
	}

	res, err := service.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-label",
			Provider: "workbuddy",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query explicit-id window with window_label: %v", err)
	}
	if len(res.Items) != 1 || len(res.Items[0].Windows) != 1 {
		t.Fatalf("Query items = %#v, want 1 window", res.Items)
	}
	got := res.Items[0].Windows[0]
	if got.ProviderWindowID != "generic:bucket:id=grp%3A1:id=bkt%231" || got.WindowLabel != "Monthly Fast Lane" {
		t.Fatalf("window = %#v, want id=generic:bucket:id=grp%%3A1:id=bkt%%231 label=%q", got, "Monthly Fast Lane")
	}
}

func TestCustomPluginDescriptionRoundTripUpdatesSameWindowAndContentHash(t *testing.T) {
	baseMS := int64(1_773_500_000_000)
	service := newQuotaSnapshotTestService(t, baseMS)
	ctx := context.Background()

	account := AccountTarget{
		AuthFileSnapshot:     "workbuddy-cn.json",
		AuthProviderSnapshot: "workbuddy-cn",
		AuthIndex:            "auth-workbuddy-desc",
		AccountSnapshot:      "wb-desc@example.com",
	}
	cycleStart := baseMS - int64(24*60*60*1000)
	cycleEnd := baseMS + int64(6*24*60*60*1000)
	duration := int64(7 * 24 * 60 * 60)
	used := 10.85
	remaining := 89.15
	providerWindowID := "generic:bucket:default:%E6%80%BB%E7%A7%AF%E5%88%86"

	writeDescription := func(obsID string, observedAtMS int64, description string) WriteResponse {
		t.Helper()
		resp, err := service.Write(ctx, WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-wb",
				Provider: "workbuddy-cn",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "generic-plugin:workbuddy-quota",
					InventoryMode:       "complete",
				},
				Windows: []WindowInput{{
					ProviderWindowID: providerWindowID,
					WindowLabel:      "总积分",
					Description:      description,
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "all",
					Source:           "api_query",
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &cycleStart,
					CycleEndMS:       &cycleEnd,
					DurationSeconds:  &duration,
					UsedPercent:      &used,
					RemainingPercent: &remaining,
				}},
			}},
		})
		if err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
		return resp
	}

	first := writeDescription("", baseMS, "  838 / 940 积分  ")
	if len(first.Items) != 1 || first.Items[0].InsertedCount != 1 {
		t.Fatalf("first write = %#v, want 1 inserted", first)
	}

	// Idempotent duplicate with identical description must not insert another row.
	duplicate := writeDescription("", baseMS, "838 / 940 积分")
	if len(duplicate.Items) != 1 || duplicate.Items[0].InsertedCount != 0 {
		t.Fatalf("duplicate write = %#v, want 0 inserted", duplicate)
	}

	// Same remaining_percent (89.15) and same empty source_observation_id with updated
	// description must persist a new snapshot on the exact same logical window and active
	// cycle without creating a second window.
	second := writeDescription("", baseMS+60_000, "837 / 940 积分")
	if len(second.Items) != 1 || second.Items[0].InsertedCount != 1 {
		t.Fatalf("second write = %#v, want 1 inserted", second)
	}
	queryResp, err := service.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-wb",
			Provider: "workbuddy-cn",
			Account:  account,
		}},
		NowMS: baseMS + 120_000,
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(queryResp.Items) != 1 || len(queryResp.Items[0].Windows) != 1 {
		t.Fatalf("Query items = %#v, want 1 window", queryResp.Items)
	}
	got := queryResp.Items[0].Windows[0]
	if got.ProviderWindowID != providerWindowID || got.WindowLabel != "总积分" || got.Description != "837 / 940 积分" {
		t.Fatalf("window = %#v, want updated description %q", got, "837 / 940 积分")
	}
	if got.CurrentCycle == nil || got.PreviousCycle != nil {
		t.Fatalf("cycle state = current:%#v previous:%#v, want single active cycle without split", got.CurrentCycle, got.PreviousCycle)
	}

	var logicalWindows, snapshotRows, distinctHashes int
	if err := service.store.SQLDB().QueryRow(`select count(*) from account_quota_windows`).Scan(&logicalWindows); err != nil {
		t.Fatalf("count logical windows: %v", err)
	}
	if err := service.store.SQLDB().QueryRow(`select count(*), count(distinct content_hash) from account_quota_snapshots`).Scan(&snapshotRows, &distinctHashes); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if logicalWindows != 1 || snapshotRows != 2 || distinctHashes != 2 {
		t.Fatalf("logicalWindows=%d snapshotRows=%d distinctHashes=%d, want 1/2/2", logicalWindows, snapshotRows, distinctHashes)
	}

	// Clearing description in a subsequent observation updates query result back to empty
	// while keeping all three snapshots on the exact same logical window and active cycle.
	cleared := writeDescription("", baseMS+120_000, "   ")
	if len(cleared.Items) != 1 || cleared.Items[0].InsertedCount != 1 {
		t.Fatalf("cleared write = %#v, want 1 inserted", cleared)
	}
	afterClear, err := service.Query(ctx, QueryRequest{
		Accounts: []QueryAccount{{
			RowKey:   "row-wb",
			Provider: "workbuddy-cn",
			Account:  account,
		}},
		NowMS: baseMS + 180_000,
	})
	if err != nil {
		t.Fatalf("Query after clear: %v", err)
	}
	if len(afterClear.Items) != 1 || len(afterClear.Items[0].Windows) != 1 {
		t.Fatalf("afterClear items = %#v, want 1 window", afterClear.Items)
	}
	if afterClear.Items[0].Windows[0].Description != "" {
		t.Fatalf("description after clear = %q, want empty", afterClear.Items[0].Windows[0].Description)
	}

	var totalRows, distinctFinalHashes, nonNullLogicalWindows, nonNullCycles, distinctLogicalWindows, distinctCycles int
	var minLogicalWindowID, minCycleID sql.NullInt64
	if err := service.store.SQLDB().QueryRow(`select
		count(*), count(distinct content_hash),
		count(logical_window_id), count(cycle_id),
		count(distinct logical_window_id), count(distinct cycle_id),
		min(logical_window_id), min(cycle_id)
		from account_quota_snapshots`).Scan(
		&totalRows,
		&distinctFinalHashes,
		&nonNullLogicalWindows,
		&nonNullCycles,
		&distinctLogicalWindows,
		&distinctCycles,
		&minLogicalWindowID,
		&minCycleID,
	); err != nil {
		t.Fatalf("inspect lifecycle invariants after clear: %v", err)
	}
	if totalRows != 3 || distinctFinalHashes != 3 || nonNullLogicalWindows != 3 || nonNullCycles != 3 ||
		distinctLogicalWindows != 1 || distinctCycles != 1 ||
		!minLogicalWindowID.Valid || minLogicalWindowID.Int64 <= 0 || !minCycleID.Valid || minCycleID.Int64 <= 0 {
		t.Fatalf(
			"lifecycle invariants = rows:%d hashes:%d nonNullWin:%d nonNullCyc:%d windows:%d cycles:%d minWindow:%#v minCycle:%#v, want 3/3/3/3/1/1/>0/>0",
			totalRows, distinctFinalHashes, nonNullLogicalWindows, nonNullCycles, distinctLogicalWindows, distinctCycles, minLogicalWindowID, minCycleID,
		)
	}
}

func TestWindowDescriptionSanitizationAndContentHashParity(t *testing.T) {
	got := normalizeWindowDescription("\uFEFF\x00   745\n/\t838\x1b 积分\r\n\x7f\uFEFF")
	if got != "745 / 838 积分" {
		t.Fatalf("normalizeWindowDescription control/BOM chars = %q, want %q", got, "745 / 838 积分")
	}
	longCJK := "\x00" + strings.Repeat(" ", 40) + strings.Repeat("积", maxWindowDescriptionRunes+25)
	truncated := normalizeWindowDescription(longCJK)
	if !utf8.ValidString(truncated) || utf8.RuneCountInString(truncated) != maxWindowDescriptionRunes {
		t.Fatalf("truncated rune count = %d valid=%v, want %d", utf8.RuneCountInString(truncated), utf8.ValidString(truncated), maxWindowDescriptionRunes)
	}

	base := model.AccountQuotaSnapshot{
		ProviderWindowID: "five-hour",
		WindowKind:       "five_hour",
		WindowMode:       "fixed",
		ModelScopeKind:   "all",
		ScopeFingerprint: "all",
		Source:           "api_query",
		BoundaryAccuracy: "exact",
	}
	withDesc := base
	withDesc.Description = "745 / 838 积分"
	if snapshotContentHash(base) == snapshotContentHash(withDesc) {
		t.Fatalf("non-empty description must alter snapshotContentHash")
	}
	legacyPayload, err := json.Marshal(struct {
		ProviderWindowID      string
		WindowKind            string
		WindowMode            string
		ModelScopeKind        string
		ModelScopeKey         string
		ModelIDsJSON          string
		ScopeFingerprint      string
		InventoryScopeKey     string
		RelationshipKind      string
		ContainerWindowID     string
		Source                string
		SourceObservationID   string
		BoundaryAccuracy      string
		CycleStartMS          *int64
		CycleEndMS            *int64
		DurationSeconds       *int64
		UsedPercent           *float64
		RemainingPercent      *float64
		UsedValue             *float64
		LimitValue            *float64
		QuotaUnit             string
		ResetCreditsAvailable *int64
		ResetCreditsJSON      string
		PlanType              string
		WindowLabel           string `json:"WindowLabel,omitempty"`
	}{
		ProviderWindowID: base.ProviderWindowID,
		WindowKind:       base.WindowKind,
		WindowMode:       base.WindowMode,
		ModelScopeKind:   base.ModelScopeKind,
		ScopeFingerprint: base.ScopeFingerprint,
		Source:           base.Source,
		BoundaryAccuracy: base.BoundaryAccuracy,
	})
	if err != nil {
		t.Fatalf("marshal legacy baseline payload: %v", err)
	}
	legacyHash := fmt.Sprintf("%x", sha256.Sum256(legacyPayload))
	if gotHash := snapshotContentHash(base); gotHash != legacyHash {
		t.Fatalf("empty-description content hash = %s, want legacy baseline %s", gotHash, legacyHash)
	}
	rawJSON, err := json.Marshal(Window{
		ProviderWindowID: "five-hour",
		WindowKind:       "five_hour",
		WindowMode:       "fixed",
		ModelScopeKind:   "all",
		Source:           "api_query",
		ObservedAtMS:     1000,
		BoundaryAccuracy: "exact",
	})
	if err != nil {
		t.Fatalf("marshal Window without description: %v", err)
	}
	if strings.Contains(string(rawJSON), `"description"`) {
		t.Fatalf("empty description must be omitted from JSON: %s", string(rawJSON))
	}
}

func TestAntigravityCounterDiscontinuitySuppressesForecastWithoutSplittingCycle(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	cycleStartMS := int64(1_774_000_000_000)
	cycleEndMS := cycleStartMS + weekDurationMS
	nextCycleEndMS := cycleEndMS + weekDurationMS

	writeAntigravityWeekly := func(
		t *testing.T,
		service *Service,
		account AccountTarget,
		obsID string,
		observedAtMS int64,
		startMS, endMS int64,
		used float64,
	) {
		t.Helper()
		rem := 100.0 - used
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-ag",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       "complete",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini-models:gemini-models-weekly",
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "gemini",
					Source:           "api_query",
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &startMS,
					CycleEndMS:       &endMS,
					DurationSeconds:  &weekDuration,
					UsedPercent:      &used,
					RemainingPercent: &rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	queryAntigravityWeekly := func(t *testing.T, service *Service, account AccountTarget, nowMS int64) Window {
		t.Helper()
		res, err := service.Query(context.Background(), QueryRequest{
			NowMS: nowMS,
			Accounts: []QueryAccount{{
				RowKey:   "row-ag",
				Provider: "antigravity",
				Account:  account,
			}},
		})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		if len(res.Items) != 1 || len(res.Items[0].Windows) != 1 {
			t.Fatalf("Query items = %#v, want 1 window", res.Items)
		}
		return res.Items[0].Windows[0]
	}

	t.Run("15_to_2_and_subsequent_4_disables_forecast_without_splitting_cycle", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, cycleEndMS+60*1000)
		account := AccountTarget{
			AuthFileSnapshot:     "ag-15-to-2.json",
			AuthProviderSnapshot: "antigravity",
			AuthIndex:            "auth-ag-15-to-2",
			AccountSnapshot:      "ag15@example.com",
		}
		t1 := cycleStartMS + 2*24*3600*1000
		t2 := cycleStartMS + 3*24*3600*1000
		t3 := cycleStartMS + 4*24*3600*1000
		writeAntigravityWeekly(t, service, account, "ag-1", t1, cycleStartMS, cycleEndMS, 15)
		w1 := queryAntigravityWeekly(t, service, account, t1)
		if w1.CurrentCycle == nil || !w1.CurrentCycle.ForecastEligible {
			t.Fatalf("initial cycle = %#v, want ForecastEligible=true", w1.CurrentCycle)
		}
		initialCycleID := w1.CurrentCycle.ID

		writeAntigravityWeekly(t, service, account, "ag-2", t2, cycleStartMS, cycleEndMS, 2)
		w2 := queryAntigravityWeekly(t, service, account, t2)
		if w2.CurrentCycle == nil || w2.CurrentCycle.ID != initialCycleID {
			t.Fatalf("15->2 cycle = %#v, want same cycle ID %d (no split)", w2.CurrentCycle, initialCycleID)
		}
		if w2.CurrentCycle.ForecastEligible {
			t.Fatalf("15->2 cycle ForecastEligible = true, want false")
		}
		if w2.PreviousCycle != nil {
			t.Fatalf("15->2 PreviousCycle = %#v, want nil", w2.PreviousCycle)
		}

		// Subsequent increase within the same cycle must keep ForecastEligible=false.
		writeAntigravityWeekly(t, service, account, "ag-3", t3, cycleStartMS, cycleEndMS, 4)
		w3 := queryAntigravityWeekly(t, service, account, t3)
		if w3.CurrentCycle == nil || w3.CurrentCycle.ID != initialCycleID || w3.CurrentCycle.ForecastEligible {
			t.Fatalf("15->2->4 cycle = %#v, want same cycle ID %d with ForecastEligible=false", w3.CurrentCycle, initialCycleID)
		}

		// After scheduled rollover, the discontinuous previous cycle must not be forecast-eligible for fallback.
		t4 := cycleEndMS + 60*1000
		writeAntigravityWeekly(t, service, account, "ag-4", t4, cycleEndMS, nextCycleEndMS, 0.5)
		w4 := queryAntigravityWeekly(t, service, account, t4)
		if w4.CurrentCycle == nil || !w4.CurrentCycle.ForecastEligible {
			t.Fatalf("rolled-over current cycle = %#v, want ForecastEligible=true", w4.CurrentCycle)
		}
		if w4.PreviousCycle == nil || w4.PreviousCycle.EndReason != "scheduled" || w4.PreviousCycle.ForecastEligible {
			t.Fatalf("rolled-over previous cycle = %#v, want scheduled with ForecastEligible=false", w4.PreviousCycle)
		}
	})

	t.Run("100_to_55_disables_forecast_without_splitting_cycle", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, cycleStartMS+4*24*3600*1000)
		account := AccountTarget{
			AuthFileSnapshot:     "ag-100-to-55.json",
			AuthProviderSnapshot: "antigravity",
			AuthIndex:            "auth-ag-100-to-55",
			AccountSnapshot:      "ag100@example.com",
		}
		t1 := cycleStartMS + 2*24*3600*1000
		t2 := cycleStartMS + 3*24*3600*1000
		t3 := cycleStartMS + 4*24*3600*1000
		writeAntigravityWeekly(t, service, account, "ag-1", t1, cycleStartMS, cycleEndMS, 100)
		w1 := queryAntigravityWeekly(t, service, account, t1)
		initialCycleID := w1.CurrentCycle.ID

		writeAntigravityWeekly(t, service, account, "ag-2", t2, cycleStartMS, cycleEndMS, 55)
		writeAntigravityWeekly(t, service, account, "ag-3", t3, cycleStartMS, cycleEndMS, 60)
		w3 := queryAntigravityWeekly(t, service, account, t3)
		if w3.CurrentCycle == nil || w3.CurrentCycle.ID != initialCycleID || w3.CurrentCycle.ForecastEligible {
			t.Fatalf("100->55->60 cycle = %#v, want same cycle ID %d with ForecastEligible=false", w3.CurrentCycle, initialCycleID)
		}
	})

	t.Run("40_to_38_benign_correction_preserves_cycle_and_forecast_eligibility", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, cycleStartMS+3*24*3600*1000)
		account := AccountTarget{
			AuthFileSnapshot:     "ag-40-to-38.json",
			AuthProviderSnapshot: "antigravity",
			AuthIndex:            "auth-ag-40-to-38",
			AccountSnapshot:      "ag40@example.com",
		}
		t1 := cycleStartMS + 2*24*3600*1000
		t2 := cycleStartMS + 3*24*3600*1000
		writeAntigravityWeekly(t, service, account, "ag-1", t1, cycleStartMS, cycleEndMS, 40)
		w1 := queryAntigravityWeekly(t, service, account, t1)
		initialCycleID := w1.CurrentCycle.ID

		writeAntigravityWeekly(t, service, account, "ag-2", t2, cycleStartMS, cycleEndMS, 38)
		w2 := queryAntigravityWeekly(t, service, account, t2)
		if w2.CurrentCycle == nil || w2.CurrentCycle.ID != initialCycleID {
			t.Fatalf("40->38 cycle = %#v, want same cycle ID %d", w2.CurrentCycle, initialCycleID)
		}
		if !w2.CurrentCycle.ForecastEligible {
			t.Fatalf("40->38 ForecastEligible = false, want true")
		}
		if w2.PreviousCycle != nil {
			t.Fatalf("40->38 PreviousCycle = %#v, want nil", w2.PreviousCycle)
		}
	})
}

func TestAntigravityResetWithDriftedResetTimeDoesNotRewindBeforePriorObservation(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_000_000_000)
	initialEndMS := mondayMS + weekDurationMS
	// Reset time drifts forward by 2 minutes (> 60s jitter tolerance), so
	// resetTime - 7d is Monday 00:02 — still before Thursday's pre-reset poll.
	driftedStartMS := mondayMS + 2*60*1000
	driftedEndMS := initialEndMS + 2*60*1000
	thursdayPollMS := mondayMS + 3*24*3600*1000
	fridayPollMS := mondayMS + 4*24*3600*1000

	service := newQuotaSnapshotTestService(t, fridayPollMS)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-drift.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-drift",
		AccountSnapshot:      "drift@example.com",
	}

	usedBefore, remBefore := 100.0, 0.0
	if _, err := service.Write(context.Background(), WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-drift",
			Provider: "antigravity",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "ag-drift-1",
				ObservedAtMS:        thursdayPollMS,
				InventoryScopeKey:   "antigravity:quota-windows",
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "gemini-models:gemini-models-weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "family",
				ModelScopeKey:    "gemini",
				Source:           "api_query",
				ObservedAtMS:     thursdayPollMS,
				BoundaryAccuracy: "exact",
				CycleStartMS:     &mondayMS,
				CycleEndMS:       &initialEndMS,
				DurationSeconds:  &weekDuration,
				UsedPercent:      &usedBefore,
				RemainingPercent: &remBefore,
			}},
		}},
	}); err != nil {
		t.Fatalf("Write pre-reset: %v", err)
	}

	usedAfter, remAfter := 2.0, 98.0
	if _, err := service.Write(context.Background(), WriteRequest{
		Entries: []WriteEntry{{
			RowKey:   "row-drift",
			Provider: "antigravity",
			Account:  account,
			Observation: &ObservationInput{
				Source:              "api_query",
				SourceObservationID: "ag-drift-2",
				ObservedAtMS:        fridayPollMS,
				InventoryScopeKey:   "antigravity:quota-windows",
				InventoryMode:       "complete",
			},
			Windows: []WindowInput{{
				ProviderWindowID: "gemini-models:gemini-models-weekly",
				WindowKind:       "weekly",
				WindowMode:       "fixed",
				ModelScopeKind:   "family",
				ModelScopeKey:    "gemini",
				Source:           "api_query",
				ObservedAtMS:     fridayPollMS,
				BoundaryAccuracy: "exact",
				CycleStartMS:     &driftedStartMS,
				CycleEndMS:       &driftedEndMS,
				DurationSeconds:  &weekDuration,
				UsedPercent:      &usedAfter,
				RemainingPercent: &remAfter,
			}},
		}},
	}); err != nil {
		t.Fatalf("Write post-reset: %v", err)
	}

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS: fridayPollMS,
		Accounts: []QueryAccount{{
			RowKey:   "row-drift",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(res.Items) != 1 || len(res.Items[0].Windows) != 1 {
		t.Fatalf("Query items = %#v, want 1 window", res.Items)
	}
	win := res.Items[0].Windows[0]
	if win.PreviousCycle == nil || win.PreviousCycle.EndReason != "early_reset" || win.PreviousCycle.ActualEndMS == nil || *win.PreviousCycle.ActualEndMS != fridayPollMS {
		t.Fatalf("PreviousCycle = %#v, want early_reset ending at fridayPollMS=%d", win.PreviousCycle, fridayPollMS)
	}
	if win.CurrentCycle == nil || win.CurrentCycle.ActualStartMS != fridayPollMS {
		t.Fatalf("CurrentCycle = %#v, want ActualStartMS=%d (not rewound to driftedStartMS=%d)", win.CurrentCycle, fridayPollMS, driftedStartMS)
	}
	if win.CurrentCycle.ScheduledStartMS == nil || *win.CurrentCycle.ScheduledStartMS != driftedStartMS {
		t.Fatalf("CurrentCycle.ScheduledStartMS = %#v, want %d", win.CurrentCycle.ScheduledStartMS, driftedStartMS)
	}
}

func TestAntigravityPartialModelsFallbackPreservesWeeklyContinuityAndIndependentFiveHour(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	fiveHourDuration := int64(5 * 60 * 60)
	mondayMS := int64(1_774_100_000_000)
	weekEndMS := mondayMS + weekDuration*1000
	fiveHourStartMS := mondayMS + 2*24*3600*1000
	fiveHourEndMS := fiveHourStartMS + fiveHourDuration*1000
	t1 := fiveHourStartMS + 3600*1000
	t2 := t1 + 10*60*1000
	t3 := t2 + 10*60*1000
	t4 := t3 + 10*60*1000

	service := newQuotaSnapshotTestService(t, t4)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-partial.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-partial",
		AccountSnapshot:      "partial@example.com",
	}

	writeSummary := func(obsID string, observedAtMS int64, geminiWeeklyUsed, claudeWeeklyUsed, gemini5hUsed float64) {
		t.Helper()
		gWeekRem, cWeekRem, g5hRem := 100-geminiWeeklyUsed, 100-claudeWeeklyUsed, 100-gemini5hUsed
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-partial",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       "complete",
				},
				Windows: []WindowInput{
					{
						ProviderWindowID: "gemini-models:gemini-models-weekly",
						WindowKind:       "weekly",
						WindowMode:       "fixed",
						ModelScopeKind:   "family",
						ModelScopeKey:    "gemini",
						Source:           "api_query",
						ObservedAtMS:     observedAtMS,
						BoundaryAccuracy: "exact",
						CycleStartMS:     &mondayMS,
						CycleEndMS:       &weekEndMS,
						DurationSeconds:  &weekDuration,
						UsedPercent:      &geminiWeeklyUsed,
						RemainingPercent: &gWeekRem,
					},
					{
						ProviderWindowID: "claude-and-gpt-models:claude-and-gpt-models-weekly",
						WindowKind:       "weekly",
						WindowMode:       "fixed",
						ModelScopeKind:   "family",
						ModelScopeKey:    "claude_gpt",
						Source:           "api_query",
						ObservedAtMS:     observedAtMS,
						BoundaryAccuracy: "exact",
						CycleStartMS:     &mondayMS,
						CycleEndMS:       &weekEndMS,
						DurationSeconds:  &weekDuration,
						UsedPercent:      &claudeWeeklyUsed,
						RemainingPercent: &cWeekRem,
					},
					{
						ProviderWindowID: "gemini-models:gemini-models-5h",
						WindowKind:       "five_hour",
						WindowMode:       "fixed",
						ModelScopeKind:   "family",
						ModelScopeKey:    "gemini",
						Source:           "api_query",
						ObservedAtMS:     observedAtMS,
						BoundaryAccuracy: "exact",
						CycleStartMS:     &fiveHourStartMS,
						CycleEndMS:       &fiveHourEndMS,
						DurationSeconds:  &fiveHourDuration,
						UsedPercent:      &gemini5hUsed,
						RemainingPercent: &g5hRem,
					},
				},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	writePartialModelsFallback := func(obsID string, observedAtMS int64) {
		t.Helper()
		used, rem := 50.0, 50.0
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-partial",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       "partial",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini:gemini-shared",
					WindowKind:       "unknown",
					WindowMode:       "unknown",
					ModelScopeKind:   "models",
					ModelIDs:         []string{"gemini-2.5-pro"},
					Source:           "api_query",
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "unknown",
					UsedPercent:      &used,
					RemainingPercent: &rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write partial(%s): %v", obsID, err)
		}
	}

	// 1. Summary establishes active weekly + 5h windows at high weekly usage.
	writeSummary("sum-1", t1, 100, 90, 20)
	// 2. Two consecutive models-only fallback responses marked partial must NOT deactivate real weekly/5h windows.
	writePartialModelsFallback("models-2", t2)
	writePartialModelsFallback("models-3", t3)
	// 3. Summary returns after BOTH weekly buckets reset mid-cycle while 5h kept advancing normally.
	writeSummary("sum-4", t4, 2, 1, 25)

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS:           t4,
		IncludeInactive: true,
		Accounts: []QueryAccount{{
			RowKey:   "row-partial",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	windowsByID := make(map[string]Window)
	for _, win := range res.Items[0].Windows {
		windowsByID[win.ProviderWindowID] = win
	}
	geminiWeekly := windowsByID["gemini-models:gemini-models-weekly"]
	claudeWeekly := windowsByID["claude-and-gpt-models:claude-and-gpt-models-weekly"]
	gemini5h := windowsByID["gemini-models:gemini-models-5h"]

	if geminiWeekly.Availability != "active" || geminiWeekly.ActivationGeneration != 1 {
		t.Fatalf("geminiWeekly availability/gen = %s/%d, want active/1", geminiWeekly.Availability, geminiWeekly.ActivationGeneration)
	}
	if geminiWeekly.PreviousCycle == nil || geminiWeekly.PreviousCycle.EndReason != "provider_reset" || geminiWeekly.CurrentCycle == nil || geminiWeekly.CurrentCycle.ActualStartMS != t4 {
		t.Fatalf("geminiWeekly lifecycle = prev:%#v curr:%#v, want provider_reset -> actualStart=%d", geminiWeekly.PreviousCycle, geminiWeekly.CurrentCycle, t4)
	}
	if claudeWeekly.Availability != "active" || claudeWeekly.ActivationGeneration != 1 {
		t.Fatalf("claudeWeekly availability/gen = %s/%d, want active/1", claudeWeekly.Availability, claudeWeekly.ActivationGeneration)
	}
	if claudeWeekly.PreviousCycle == nil || claudeWeekly.PreviousCycle.EndReason != "provider_reset" || claudeWeekly.CurrentCycle == nil || claudeWeekly.CurrentCycle.ActualStartMS != t4 {
		t.Fatalf("claudeWeekly lifecycle = prev:%#v curr:%#v, want provider_reset -> actualStart=%d", claudeWeekly.PreviousCycle, claudeWeekly.CurrentCycle, t4)
	}
	for _, weekly := range []Window{geminiWeekly, claudeWeekly} {
		c, f := weekly.AccountingCycle, weekly.ForecastSegment
		if c == nil || !c.Complete || c.StartMS != mondayMS || c.RefillCount != 1 || f == nil ||
			f.TransitionKind != "quota_refill" || f.BaselineObservedAtMS != t4 || f.Eligible {
			t.Fatalf("%s: simultaneous refill lost period: %+v %+v", weekly.ProviderWindowID, c, f)
		}
	}
	if gemini5h.Availability != "active" || gemini5h.PreviousCycle != nil || gemini5h.CurrentCycle == nil || gemini5h.CurrentCycle.ActualStartMS != fiveHourStartMS || !gemini5h.CurrentCycle.ForecastEligible {
		t.Fatalf("gemini5h lifecycle = prev:%#v curr:%#v, want untouched active 5h cycle", gemini5h.PreviousCycle, gemini5h.CurrentCycle)
	}
}

func TestAntigravityLateOutOfOrderObservationTriggersDiscontinuity(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_200_000_000)
	weekEndMS := mondayMS + weekDurationMS
	nextWeekEndMS := weekEndMS + weekDurationMS
	t1 := mondayMS + 24*3600*1000
	t2 := mondayMS + 2*24*3600*1000
	t3 := mondayMS + 3*24*3600*1000
	t4 := weekEndMS + 60*1000

	service := newQuotaSnapshotTestService(t, t4)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-late.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-late",
		AccountSnapshot:      "late@example.com",
	}

	writeSample := func(obsID string, observedAtMS, startMS, endMS int64, used float64) {
		t.Helper()
		rem := 100 - used
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-late",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       "complete",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini-models:gemini-models-weekly",
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "gemini",
					Source:           "api_query",
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &startMS,
					CycleEndMS:       &endMS,
					DurationSeconds:  &weekDuration,
					UsedPercent:      &used,
					RemainingPercent: &rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	// Out-of-order writes: 2%@t2 arrives first, then late 15%@t1 (persisted with cycle_id=NULL), then 4%@t3.
	writeSample("late-t2", t2, mondayMS, weekEndMS, 2)
	writeSample("late-t1", t1, mondayMS, weekEndMS, 15)
	writeSample("late-t3", t3, mondayMS, weekEndMS, 4)

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS: t3,
		Accounts: []QueryAccount{{
			RowKey:   "row-late",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query(t3): %v", err)
	}
	win := res.Items[0].Windows[0]
	if win.CurrentCycle == nil || win.CurrentCycle.ForecastEligible {
		t.Fatalf("out-of-order 15@t1 -> 2@t2 -> 4@t3 cycle = %#v, want ForecastEligible=false", win.CurrentCycle)
	}

	// After natural scheduled rollover, the discontinuous previous cycle must remain ineligible for fallback.
	writeSample("late-t4", t4, weekEndMS, nextWeekEndMS, 1)
	resAfter, err := service.Query(context.Background(), QueryRequest{
		NowMS: t4,
		Accounts: []QueryAccount{{
			RowKey:   "row-late",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query(t4): %v", err)
	}
	winAfter := resAfter.Items[0].Windows[0]
	if winAfter.PreviousCycle == nil || winAfter.PreviousCycle.EndReason != "scheduled" || winAfter.PreviousCycle.ForecastEligible {
		t.Fatalf("rolled-over previous cycle = %#v, want scheduled with ForecastEligible=false", winAfter.PreviousCycle)
	}
}

func TestAntigravitySameTimestampConflictSuppressesForecastWithoutBackdatedSplit(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_300_000_000)
	weekEndMS := mondayMS + weekDurationMS
	t1 := mondayMS + 24*3600*1000
	t2 := mondayMS + 4*24*3600*1000
	// Derived start strictly between t1 and t2.
	shiftedStartMS := mondayMS + 2*24*3600*1000
	shiftedEndMS := shiftedStartMS + weekDurationMS

	service := newQuotaSnapshotTestService(t, t2)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-same-ms.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-same-ms",
		AccountSnapshot:      "samems@example.com",
	}

	writeObs := func(obsID, invMode string, observedAtMS, startMS, endMS int64, used float64) {
		t.Helper()
		rem := 100 - used
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-samems",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       invMode,
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini-models:gemini-models-weekly",
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "gemini",
					Source:           "api_query",
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &startMS,
					CycleEndMS:       &endMS,
					DurationSeconds:  &weekDuration,
					UsedPercent:      &used,
					RemainingPercent: &rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	writeObs("obs-a", "complete", t1, mondayMS, weekEndMS, 60)
	// Lower-authority partial observation at t2 reports 100%, then higher-authority
	// complete observation at exact same t2 reports 2% with a shifted derived start.
	writeObs("obs-b", "partial", t2, mondayMS, weekEndMS, 100)
	writeObs("obs-c", "complete", t2, shiftedStartMS, shiftedEndMS, 2)

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS: t2,
		Accounts: []QueryAccount{{
			RowKey:   "row-samems",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	win := res.Items[0].Windows[0]
	if win.PreviousCycle != nil {
		t.Fatalf("same-ms conflict manufactured PreviousCycle = %#v, want nil (no backdated split)", win.PreviousCycle)
	}
	if win.CurrentCycle == nil || win.CurrentCycle.ForecastEligible {
		t.Fatalf("same-ms conflict CurrentCycle = %#v, want ForecastEligible=false", win.CurrentCycle)
	}
	if win.CurrentCycle.ActualStartMS == shiftedStartMS {
		t.Fatalf("same-ms conflict backdated ActualStartMS to shiftedStartMS=%d", shiftedStartMS)
	}
}

func TestClaudeAndAntigravityResetWithForwardShiftedResetTimeAnchorsAtDetectionCutoff(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_400_000_000)
	weekEndMS := mondayMS + weekDurationMS
	t1 := mondayMS + 24*3600*1000
	t2 := mondayMS + 4*24*3600*1000
	// Derived start strictly AFTER t1 and BEFORE t2 (resetTime shifted +2 days).
	shiftedStartMS := mondayMS + 2*24*3600*1000
	shiftedEndMS := shiftedStartMS + weekDurationMS

	for _, tc := range []struct {
		provider string
		windowID string
		scope    string
		invKey   string
	}{
		{provider: "antigravity", windowID: "gemini-models:gemini-models-weekly", scope: "family", invKey: "antigravity:quota-windows"},
		{provider: "claude", windowID: "seven-day", scope: "all", invKey: "claude:quota-windows"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, t2)
			account := AccountTarget{
				AuthFileSnapshot:     tc.provider + "-shift.json",
				AuthProviderSnapshot: tc.provider,
				AuthIndex:            "auth-" + tc.provider + "-shift",
				AccountSnapshot:      tc.provider + "@example.com",
			}
			writeOne := func(obsID string, observedAtMS, startMS, endMS int64, used float64) {
				t.Helper()
				rem := 100 - used
				scopeKey := ""
				if tc.scope == "family" {
					scopeKey = "gemini"
				}
				if _, err := service.Write(context.Background(), WriteRequest{
					Entries: []WriteEntry{{
						RowKey:   "row-" + tc.provider,
						Provider: tc.provider,
						Account:  account,
						Observation: &ObservationInput{
							Source:              "api_query",
							SourceObservationID: obsID,
							ObservedAtMS:        observedAtMS,
							InventoryScopeKey:   tc.invKey,
							InventoryMode:       "complete",
						},
						Windows: []WindowInput{{
							ProviderWindowID: tc.windowID,
							WindowKind:       "weekly",
							WindowMode:       "fixed",
							ModelScopeKind:   tc.scope,
							ModelScopeKey:    scopeKey,
							Source:           "api_query",
							ObservedAtMS:     observedAtMS,
							BoundaryAccuracy: "exact",
							CycleStartMS:     &startMS,
							CycleEndMS:       &endMS,
							DurationSeconds:  &weekDuration,
							UsedPercent:      &used,
							RemainingPercent: &rem,
						}},
					}},
				}); err != nil {
					t.Fatalf("Write(%s): %v", obsID, err)
				}
			}

			writeOne("shift-1", t1, mondayMS, weekEndMS, 100)
			writeOne("shift-2", t2, shiftedStartMS, shiftedEndMS, 2)

			res, err := service.Query(context.Background(), QueryRequest{
				NowMS: t2,
				Accounts: []QueryAccount{{
					RowKey:   "row-" + tc.provider,
					Provider: tc.provider,
					Account:  account,
				}},
			})
			if err != nil {
				t.Fatalf("Query: %v", err)
			}
			win := res.Items[0].Windows[0]
			if win.PreviousCycle == nil || win.PreviousCycle.EndReason != "early_reset" {
				t.Fatalf("PreviousCycle = %#v, want early_reset", win.PreviousCycle)
			}
			if win.CurrentCycle == nil || win.CurrentCycle.ActualStartMS != t2 {
				t.Fatalf("CurrentCycle = %#v, want ActualStartMS=%d (detection cutoff, not derived %d)", win.CurrentCycle, t2, shiftedStartMS)
			}
		})
	}
}

func TestAntigravityUnattachedSameTimestampConflictPreventsSplitAndSuppressesForecast(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_500_000_000)
	weekEndMS := mondayMS + weekDurationMS
	t1 := mondayMS + 24*3600*1000
	t2 := mondayMS + 4*24*3600*1000

	service := newQuotaSnapshotTestService(t, t2)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-unattached-samems.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-unattached-samems",
		AccountSnapshot:      "unattached@example.com",
	}

	writeObs := func(obsID, source, invMode string, observedAtMS int64, used *float64) {
		t.Helper()
		var rem *float64
		if used != nil {
			v := 100 - *used
			rem = &v
		}
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-unattached",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              source,
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       invMode,
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini-models:gemini-models-weekly",
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "gemini",
					Source:           source,
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &mondayMS,
					CycleEndMS:       &weekEndMS,
					DurationSeconds:  &weekDuration,
					UsedPercent:      used,
					RemainingPercent: rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	u60 := 60.0
	u2 := 2.0
	// 1. 60%@t1 establishes the active cycle.
	writeObs("obs-1", "api_query", "complete", t1, &u60)
	// 2. Boundary-only complete observation at t2 advances the watermark without writing used_percent.
	writeObs("obs-2", "api_query", "complete", t2, nil)
	// 3. Lower-authority partial observation at exact same t2 reports 60% and is stored unattached (cycle_id=NULL).
	writeObs("obs-3", "api_query", "partial", t2, &u60)
	// 4. Higher-authority complete observation at exact same t2 reports 2%.
	// Must see the unattached 60%@t2 tie and suppress forecast without splitting.
	writeObs("obs-4", "inspection", "complete", t2, &u2)

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS: t2,
		Accounts: []QueryAccount{{
			RowKey:   "row-unattached",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	win := res.Items[0].Windows[0]
	if win.PreviousCycle != nil {
		t.Fatalf("unattached same-ms conflict created PreviousCycle = %#v, want nil", win.PreviousCycle)
	}
	if win.CurrentCycle == nil || win.CurrentCycle.ForecastEligible {
		t.Fatalf("unattached same-ms conflict CurrentCycle = %#v, want ForecastEligible=false", win.CurrentCycle)
	}
}

func TestAntigravityEarlyResetDetectedWithin60sRemainsIneligibleAsScheduledPreviousCycle(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_600_000_000)
	weekEndMS := mondayMS + weekDurationMS
	// Reset detected only 30s after drifted scheduledStartMS (within 60s jitter tolerance).
	driftedStartMS := mondayMS + 3*24*3600*1000
	driftedEndMS := driftedStartMS + weekDurationMS
	nextEndMS := driftedEndMS + weekDurationMS
	t1 := mondayMS + 2*24*3600*1000
	t2 := driftedStartMS + 30*1000
	t3 := driftedEndMS + 60*1000

	service := newQuotaSnapshotTestService(t, t3)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-30s-reset.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-30s-reset",
		AccountSnapshot:      "reset30s@example.com",
	}
	writeOne := func(obsID string, observedAtMS, startMS, endMS int64, used float64) {
		t.Helper()
		rem := 100 - used
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-30s",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       "complete",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini-models:gemini-models-weekly",
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "gemini",
					Source:           "api_query",
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &startMS,
					CycleEndMS:       &endMS,
					DurationSeconds:  &weekDuration,
					UsedPercent:      &used,
					RemainingPercent: &rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	writeOne("r1", t1, mondayMS, weekEndMS, 95)
	writeOne("r2", t2, driftedStartMS, driftedEndMS, 2)
	writeOne("r3", t3, driftedEndMS, nextEndMS, 1)

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS: t3,
		Accounts: []QueryAccount{{
			RowKey:   "row-30s",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	win := res.Items[0].Windows[0]
	if win.PreviousCycle == nil || win.PreviousCycle.EndReason != "scheduled" || win.PreviousCycle.ForecastEligible {
		t.Fatalf("early-reset successor closed as scheduled = %#v, want ForecastEligible=false", win.PreviousCycle)
	}
}

func TestAntigravityPostExpiryAttachedSampleDoesNotDisqualifyCleanScheduledPreviousCycle(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_700_000_000)
	weekEndMS := mondayMS + weekDurationMS
	nextEndMS := weekEndMS + weekDurationMS
	t1 := mondayMS + 3*24*3600*1000
	tExpired := weekEndMS + 2*60*1000
	tRollover := weekEndMS + 5*60*1000

	service := newQuotaSnapshotTestService(t, tRollover)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-post-expiry.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-post-expiry",
		AccountSnapshot:      "postexpiry@example.com",
	}
	writeOne := func(obsID string, observedAtMS, startMS, endMS int64, used float64) {
		t.Helper()
		rem := 100 - used
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-post-expiry",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              "api_query",
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       "complete",
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini-models:gemini-models-weekly",
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "gemini",
					Source:           "api_query",
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &startMS,
					CycleEndMS:       &endMS,
					DurationSeconds:  &weekDuration,
					UsedPercent:      &used,
					RemainingPercent: &rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	writeOne("pe-1", t1, mondayMS, weekEndMS, 80)
	// Stale pre-rollover response arrives 2m after scheduled end reporting 2% with the old boundary.
	writeOne("pe-2", tExpired, mondayMS, weekEndMS, 2)
	// Real scheduled rollover arrives 5m after scheduled end.
	writeOne("pe-3", tRollover, weekEndMS, nextEndMS, 1)

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS: tRollover,
		Accounts: []QueryAccount{{
			RowKey:   "row-post-expiry",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	win := res.Items[0].Windows[0]
	if win.PreviousCycle == nil || win.PreviousCycle.EndReason != "scheduled" || !win.PreviousCycle.ForecastEligible {
		t.Fatalf("clean scheduled previous cycle with post-expiry attached sample = %#v, want scheduled with ForecastEligible=true", win.PreviousCycle)
	}
	requireDisplayPeriod(t, win, mondayMS, weekEndMS, mondayMS, weekEndMS, "scheduled", "exact", 0)
}

func TestAntigravitySameTimestampLowUsageBoundaryTieSuppressesForecast(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_800_000_000)
	weekEndMS := mondayMS + weekDurationMS
	// Qualifying forward boundary shift (> 60s, < previousEnd - 60s).
	shiftedStartMS := mondayMS + 2*24*3600*1000
	shiftedEndMS := shiftedStartMS + weekDurationMS
	t1 := mondayMS + 24*3600*1000
	t2 := mondayMS + 4*24*3600*1000

	service := newQuotaSnapshotTestService(t, t2)
	account := AccountTarget{
		AuthFileSnapshot:     "ag-low-usage-tie.json",
		AuthProviderSnapshot: "antigravity",
		AuthIndex:            "auth-ag-low-usage-tie",
		AccountSnapshot:      "lowtie@example.com",
	}

	writeObs := func(obsID, source, invMode string, observedAtMS, startMS, endMS int64, used *float64) {
		t.Helper()
		var rem *float64
		if used != nil {
			v := 100 - *used
			rem = &v
		}
		if _, err := service.Write(context.Background(), WriteRequest{
			Entries: []WriteEntry{{
				RowKey:   "row-low-tie",
				Provider: "antigravity",
				Account:  account,
				Observation: &ObservationInput{
					Source:              source,
					SourceObservationID: obsID,
					ObservedAtMS:        observedAtMS,
					InventoryScopeKey:   "antigravity:quota-windows",
					InventoryMode:       invMode,
				},
				Windows: []WindowInput{{
					ProviderWindowID: "gemini-models:gemini-models-weekly",
					WindowKind:       "weekly",
					WindowMode:       "fixed",
					ModelScopeKind:   "family",
					ModelScopeKey:    "gemini",
					Source:           source,
					ObservedAtMS:     observedAtMS,
					BoundaryAccuracy: "exact",
					CycleStartMS:     &startMS,
					CycleEndMS:       &endMS,
					DurationSeconds:  &weekDuration,
					UsedPercent:      used,
					RemainingPercent: rem,
				}},
			}},
		}); err != nil {
			t.Fatalf("Write(%s): %v", obsID, err)
		}
	}

	u29 := 2.9
	u10 := 1.0
	writeObs("lt-1", "api_query", "complete", t1, mondayMS, weekEndMS, &u29)
	writeObs("lt-2", "api_query", "complete", t2, mondayMS, weekEndMS, nil)
	writeObs("lt-3", "api_query", "partial", t2, mondayMS, weekEndMS, &u29)
	writeObs("lt-4", "inspection", "complete", t2, shiftedStartMS, shiftedEndMS, &u10)

	res, err := service.Query(context.Background(), QueryRequest{
		NowMS: t2,
		Accounts: []QueryAccount{{
			RowKey:   "row-low-tie",
			Provider: "antigravity",
			Account:  account,
		}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	win := res.Items[0].Windows[0]
	if win.PreviousCycle != nil {
		t.Fatalf("low-usage same-ms tie created PreviousCycle = %#v, want nil", win.PreviousCycle)
	}
	if win.CurrentCycle == nil || win.CurrentCycle.ForecastEligible {
		t.Fatalf("low-usage same-ms tie CurrentCycle = %#v, want ForecastEligible=false", win.CurrentCycle)
	}
}

func TestCollapsedNoncanonicalFragmentLateEvidenceTriggersDiscontinuity(t *testing.T) {
	const durationSeconds = int64(24 * 60 * 60)
	service, path := newQuotaSnapshotTestServiceWithPath(t, quotaLifecycleBaseMS+3*quotaLifecycleDayMS)
	initial := quotaLifecycleFixedWindow("weekly", "weekly", quotaLifecycleBaseMS, durationSeconds, 70)
	writeQuotaLifecycleObservation(t, service, "complete", quotaLifecycleBaseMS+quotaLifecycleHourMS, []WindowInput{initial})

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open collapsed-fragment database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var activationID, originalCycleID, originalSnapshotID int64
	if err := db.QueryRow(`select activation_id, cycle_id, id
		from account_quota_snapshots order by id limit 1`).Scan(
		&activationID, &originalCycleID, &originalSnapshotID,
	); err != nil {
		t.Fatalf("read initial collapsed-fragment lifecycle: %v", err)
	}

	firstEndMS := quotaLifecycleBaseMS + durationSeconds*1000
	fragmentStartMS := firstEndMS + 5*quotaLifecycleHourMS
	// Second collapsed fragment's scheduled boundary is shifted by +2m (> 60s jitter),
	// while observation shift matches (+2m) so collapsibleEarlyResetFragment collapses them
	// into fragmentCycleID (canonical), leaving currentCycleID as noncanonical fragment.
	currentStartMS := fragmentStartMS + 2*60*1000
	if _, err := db.Exec(`update account_quota_cycles set
		state = 'closed', actual_end_ms = ?, end_reason = 'scheduled' where id = ?`,
		firstEndMS, originalCycleID); err != nil {
		t.Fatalf("close initial cycle: %v", err)
	}

	insertCycle := func(key, state string, startMS int64, endMS *int64, endReason string) int64 {
		t.Helper()
		result, insertErr := db.Exec(`insert into account_quota_cycles (
			activation_id, provider_cycle_key, state, scheduled_start_ms, scheduled_end_ms,
			actual_start_ms, actual_end_ms, duration_seconds, boundary_accuracy, end_reason,
			created_at_ms, updated_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, 'exact', ?, ?, ?)`,
			activationID, key, state, startMS, startMS+durationSeconds*1000,
			startMS, endMS, durationSeconds, endReason, startMS, startMS,
		)
		if insertErr != nil {
			t.Fatalf("insert cycle %s: %v", key, insertErr)
		}
		id, insertErr := result.LastInsertId()
		if insertErr != nil {
			t.Fatalf("read cycle %s ID: %v", key, insertErr)
		}
		return id
	}
	fragmentEnd := currentStartMS
	fragmentCycleID := insertCycle("weekly:fragment", "closed", fragmentStartMS, &fragmentEnd, "early_reset")
	currentCycleID := insertCycle("weekly:current", "active", currentStartMS, nil, "")

	insertSnapshot := func(cycleID *int64, sourceID string, observedAtMS, startMS int64, usedPercent float64) {
		t.Helper()
		_, insertErr := db.Exec(`insert into account_quota_snapshots (
			observation_id, logical_window_id, activation_id, cycle_id, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			model_ids_json, scope_fingerprint, content_hash, source, source_observation_id,
			observed_at_ms, boundary_accuracy, cycle_start_ms, cycle_end_ms,
			duration_seconds, used_percent, created_at_ms
		) select observation_id, logical_window_id, activation_id, ?, account_key, provider,
			provider_window_id, window_kind, window_mode, model_scope_kind, model_scope_key,
			model_ids_json, scope_fingerprint, ?, 'api_query', ?, ?, 'exact', ?, ?, ?, ?, ?
			from account_quota_snapshots where id = ?`,
			cycleID, sourceID, sourceID, observedAtMS,
			startMS, startMS+durationSeconds*1000, durationSeconds, usedPercent, observedAtMS,
			originalSnapshotID,
		)
		if insertErr != nil {
			t.Fatalf("insert snapshot %s: %v", sourceID, insertErr)
		}
	}
	insertSnapshot(&fragmentCycleID, "frag-obs", fragmentStartMS+1_000, fragmentStartMS, 2)
	insertSnapshot(&currentCycleID, "curr-obs", currentStartMS+1_000, currentStartMS, 2)
	// Late unattached (cycle_id=NULL) 15% observation matching ONLY the noncanonical
	// fragment's boundary (currentStartMS + duration, >60s away from canonical fragmentCycleID).
	insertSnapshot(nil, "late-noncanonical", currentStartMS+500, currentStartMS, 15)

	window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
	if window.CurrentCycle == nil || window.CurrentCycle.ID != fragmentCycleID {
		t.Fatalf("collapsed current cycle = %#v, want canonical fragmentCycleID=%d", window.CurrentCycle, fragmentCycleID)
	}
	if window.CurrentCycle.ForecastEligible {
		t.Fatalf("collapsed cycle with late 15%% matching only noncanonical fragment = %#v, want ForecastEligible=false", window.CurrentCycle)
	}
}

func TestAntigravityLowerAuthoritySameTimestampShiftedLowUsageTieSuppressesForecast(t *testing.T) {
	weekDuration := int64(7 * 24 * 60 * 60)
	weekDurationMS := weekDuration * 1000
	mondayMS := int64(1_774_850_000_000)
	weekEndMS := mondayMS + weekDurationMS
	// Qualifying forward boundary shift (> 60s, < weekEndMS - 60s).
	shiftedStartMS := mondayMS + 2*24*3600*1000
	shiftedEndMS := shiftedStartMS + weekDurationMS
	t1 := mondayMS + 24*3600*1000
	t2 := mondayMS + 4*24*3600*1000
	t3 := t2 + 10*60*1000

	for _, tc := range []struct {
		name      string
		priorUsed float64
		tieUsed   float64
		laterUsed float64
	}{
		{name: "2.9_to_1.0_boundary_assisted", priorUsed: 2.9, tieUsed: 1.0, laterUsed: 1.1},
		{name: "3.1_to_1.1_discontinuity", priorUsed: 3.1, tieUsed: 1.1, laterUsed: 1.6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, t3)
			account := AccountTarget{
				AuthFileSnapshot:     "ag-low-auth-tie-" + tc.name + ".json",
				AuthProviderSnapshot: "antigravity",
				AuthIndex:            "auth-ag-low-auth-tie-" + tc.name,
				AccountSnapshot:      tc.name + "@example.com",
			}

			writeObs := func(obsID, source, invMode string, observedAtMS, startMS, endMS int64, used float64) {
				t.Helper()
				rem := 100 - used
				if _, err := service.Write(context.Background(), WriteRequest{
					Entries: []WriteEntry{{
						RowKey:   "row-" + tc.name,
						Provider: "antigravity",
						Account:  account,
						Observation: &ObservationInput{
							Source:              source,
							SourceObservationID: obsID,
							ObservedAtMS:        observedAtMS,
							InventoryScopeKey:   "antigravity:quota-windows",
							InventoryMode:       invMode,
						},
						Windows: []WindowInput{{
							ProviderWindowID: "gemini-models:gemini-models-weekly",
							WindowKind:       "weekly",
							WindowMode:       "fixed",
							ModelScopeKind:   "family",
							ModelScopeKey:    "gemini",
							Source:           source,
							ObservedAtMS:     observedAtMS,
							BoundaryAccuracy: "exact",
							CycleStartMS:     &startMS,
							CycleEndMS:       &endMS,
							DurationSeconds:  &weekDuration,
							UsedPercent:      &used,
							RemainingPercent: &rem,
						}},
					}},
				}); err != nil {
					t.Fatalf("Write(%s): %v", obsID, err)
				}
			}

			// 1. Prior and higher-authority observations advance lifecycle on the original boundary.
			writeObs("lat-1", "api_query", "complete", t1, mondayMS, weekEndMS, tc.priorUsed)
			writeObs("lat-2", "inspection", "complete", t2, mondayMS, weekEndMS, tc.priorUsed)
			// 2. Lower-authority observation with forward-shifted boundary arrives at the exact same t2
			// and is stored unattached (cycle_id=NULL).
			writeObs("lat-3", "api_query", "partial", t2, shiftedStartMS, shiftedEndMS, tc.tieUsed)
			// 3. Subsequent reading on original boundary must still see ForecastEligible=false without splitting.
			writeObs("lat-4", "api_query", "complete", t3, mondayMS, weekEndMS, tc.laterUsed)

			res, err := service.Query(context.Background(), QueryRequest{
				NowMS: t3,
				Accounts: []QueryAccount{{
					RowKey:   "row-" + tc.name,
					Provider: "antigravity",
					Account:  account,
				}},
			})
			if err != nil {
				t.Fatalf("Query: %v", err)
			}
			win := res.Items[0].Windows[0]
			if win.PreviousCycle != nil {
				t.Fatalf("lower-authority same-ms shifted tie created PreviousCycle = %#v, want nil", win.PreviousCycle)
			}
			if win.CurrentCycle == nil || win.CurrentCycle.ForecastEligible {
				t.Fatalf("lower-authority same-ms shifted tie CurrentCycle = %#v, want ForecastEligible=false", win.CurrentCycle)
			}
		})
	}
}

func codexInspectionWindow(id string, startMS, seconds int64, used float64, resetAfter *float64) model.CodexInspectionQuotaWindow {
	return model.CodexInspectionQuotaWindow{
		ID: id, UsedPercent: &used, ResetAtMS: startMS + seconds*1000, ResetAccuracy: "exact",
		LimitWindowSeconds: new(float64(seconds)), ResetAfterSeconds: resetAfter,
	}
}

func writeCodexInspectionWindows(t *testing.T, service *Service, atMS int64, windows ...model.CodexInspectionQuotaWindow) {
	t.Helper()
	account := quotaSnapshotTestAccount()
	if err := service.WriteCodexInspectionResult(context.Background(), model.CodexInspectionResult{
		ID: atMS, Provider: "codex", PlanType: "plus", CreatedAtMS: atMS,
		FileName: account.AuthFileSnapshot, AuthIndex: account.AuthIndex, AccountSnapshot: account.AccountSnapshot,
		StatusCode: new(http.StatusOK), QuotaInventoryObserved: true, QuotaWindows: windows,
	}); err != nil {
		t.Fatalf("write Codex inspection: %v", err)
	}
}

func writeCodexFiveHourHeader(t *testing.T, service *Service, atMS, startMS int64, used float64, resetAfter *float64) {
	t.Helper()
	account := quotaSnapshotTestAccount()
	if err := service.WriteUsageEvents(context.Background(), []usage.Event{{
		TimestampMS: atMS, Provider: "codex", Model: "gpt-5.6-sol", AnalyticsModel: "gpt-5.6-sol",
		AuthFileSnapshot: account.AuthFileSnapshot, AuthProviderSnapshot: "codex", AuthIndex: account.AuthIndex,
		AccountSnapshot: account.AccountSnapshot, RequestID: fmt.Sprintf("codex-call-%d", atMS),
		ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
			PlanType: "plus", Primary: &usage.HeaderQuotaWindow{
				UsedPercent: &used, ResetAtMS: startMS + codexFiveHourSeconds*1000,
				WindowMinutes: new(300.0), ResetAfterSeconds: resetAfter,
			},
		}},
	}}); err != nil {
		t.Fatalf("write Codex response header: %v", err)
	}
}

func requireCodexIdle(t *testing.T, window Window, previousReason string, previousEndMS int64) {
	t.Helper()
	if window.Availability != "active" || window.CurrentCycle != nil || window.BoundaryAccuracy != "unknown" {
		t.Fatalf("expected idle window without a confirmed boundary: %#v current=%+v", window, window.CurrentCycle)
	}
	if previousReason == "" {
		if window.PreviousCycle != nil {
			t.Fatalf("unexpected previous cycle: %+v", window.PreviousCycle)
		}
	} else if prev := window.PreviousCycle; prev == nil || prev.EndReason != previousReason ||
		prev.ActualEndMS == nil || *prev.ActualEndMS != previousEndMS {
		t.Fatalf("previous cycle = %+v, want %s ending at %d", prev, previousReason, previousEndMS)
	}
}

func requireCodexActive(t *testing.T, window Window, startMS, endMS int64, accuracy string) *Cycle {
	t.Helper()
	cycle := window.CurrentCycle
	if cycle == nil || cycle.State != "active" || cycle.BoundaryAccuracy != accuracy || cycle.ActualStartMS != startMS ||
		cycle.ScheduledEndMS == nil || *cycle.ScheduledEndMS != endMS || window.CycleEndMS == nil || *window.CycleEndMS != endMS {
		t.Fatalf("active cycle = %+v, want %s [%d,%d); window = %#v", cycle, accuracy, startMS, endMS, window)
	}
	return cycle
}

func requireCodexCycleCounts(t *testing.T, service *Service, cycles, idleSnapshots int) {
	t.Helper()
	var actualCycles, actualIdle int
	if err := service.store.SQLDB().QueryRow(`select (select count(*) from account_quota_cycles),
		(select count(*) from account_quota_snapshots where cycle_id is null and used_percent = 0 and boundary_accuracy = 'unknown')`,
	).Scan(&actualCycles, &actualIdle); err != nil || actualCycles != cycles || actualIdle != idleSnapshots {
		t.Fatalf("cycle count=%d idle snapshot count=%d err=%v; want %d and %d", actualCycles, actualIdle, err, cycles, idleSnapshots)
	}
}

func TestCodexIdleInspectionDefersFirstCycleUntilCall(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const end = base + 6*quotaLifecycleHourMS
	for _, accuracy := range []string{"exact", "derived"} {
		t.Run(accuracy, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, base+2*quotaLifecycleHourMS)
			for _, at := range []int64{base, base + 5*60_000} {
				writeCodexInspectionWindows(t, service, at,
					codexInspectionWindow("five-hour", at, codexFiveHourSeconds, 0, nil))
				requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "", 0)
			}
			requireCodexCycleCounts(t, service, 0, 2)
			start := base + quotaLifecycleHourMS
			var resetAfter *float64
			if accuracy == "derived" {
				resetAfter = new(float64(codexFiveHourSeconds))
			}
			writeCodexFiveHourHeader(t, service, start, start, 0, resetAfter)
			window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
			first := requireCodexActive(t, window, start, end, accuracy)
			if window.Source != "response_header" || window.UsedPercent == nil || *window.UsedPercent != 0 {
				t.Fatalf("first real 0%% call was not retained: %#v", window)
			}
			writeCodexFiveHourHeader(t, service, start+60_000, start, 5, resetAfter)
			lastAt := start + 5*60_000
			writeCodexInspectionWindows(t, service, lastAt,
				codexInspectionWindow("five-hour", start, codexFiveHourSeconds, 10, new(float64(codexFiveHourSeconds-300))))
			window = queryQuotaLifecycleWindows(t, service, false)["five-hour"]
			if current := requireCodexActive(t, window, start, end, "exact"); current.ID != first.ID ||
				window.UsedPercent == nil || *window.UsedPercent != 10 || window.PreviousCycle != nil {
				t.Fatalf("inspection did not confirm the same cycle: %#v", window)
			}
			var snapshotEnd int64
			if err := service.store.SQLDB().QueryRow(`select cycle_end_ms from account_quota_snapshots where observed_at_ms = ?`, lastAt).Scan(&snapshotEnd); err != nil || snapshotEnd != end {
				t.Fatalf("latest persisted reset = %d, want %d (err=%v)", snapshotEnd, end, err)
			}
			requireCodexCycleCounts(t, service, 1, 2)
		})
	}
}

func TestCodexIdleInspectionClosesScheduledCycleBeforeFirstCall(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const scheduledEnd = base + codexFiveHourSeconds*1000
	service := newQuotaSnapshotTestService(t, scheduledEnd+quotaLifecycleHourMS)
	writeCodexFiveHourHeader(t, service, base+60_000, base, 80, nil)
	writeCodexInspectionWindows(t, service, scheduledEnd+60_000,
		codexInspectionWindow("five-hour", scheduledEnd+60_000, codexFiveHourSeconds, 0, nil))
	requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "scheduled", scheduledEnd)
	requireCodexCycleCounts(t, service, 1, 1)

	requestAt := scheduledEnd + 120_000
	providerStart := requestAt + 5_000
	writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	cycle := requireCodexActive(t, window, requestAt, providerStart+codexFiveHourSeconds*1000, "exact")
	if cycle.ScheduledStartMS == nil || *cycle.ScheduledStartMS != providerStart ||
		window.PreviousCycle == nil || window.PreviousCycle.EndReason != "scheduled" ||
		window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != scheduledEnd {
		t.Fatalf("post-idle first call did not retain request start (#730): current=%+v prev=%+v", cycle, window.PreviousCycle)
	}
}

func TestCodexProviderResetWaitsForStableInspection(t *testing.T) {
	const base = quotaLifecycleBaseMS
	for _, pair := range []struct{ fiveHour, weekly float64 }{{55, 35}, {0, 0}} {
		t.Run(fmt.Sprintf("%g-%g", pair.fiveHour, pair.weekly), func(t *testing.T) {
			resetAt := base + 2*quotaLifecycleHourMS
			resumeStart := resetAt + 6*quotaLifecycleHourMS
			service := newQuotaSnapshotTestService(t, resumeStart+quotaLifecycleHourMS)
			inspect := func(at, fiveStart, weekStart int64, fiveUsed, weekUsed float64, elapsedSeconds float64) {
				writeCodexInspectionWindows(t, service, at,
					codexInspectionWindow("five-hour", fiveStart, codexFiveHourSeconds, fiveUsed, new(float64(codexFiveHourSeconds)-elapsedSeconds)),
					codexInspectionWindow("weekly", weekStart, codexWeekSeconds, weekUsed, new(float64(codexWeekSeconds)-elapsedSeconds)))
			}
			inspect(base+quotaLifecycleHourMS, base, base, 60, 40, 3600)
			for i, at := range []int64{resetAt, resetAt + 5*60_000, resumeStart} {
				inspect(at, at, at, 0, 0, 0)
				windows := queryQuotaLifecycleWindows(t, service, false)
				for _, id := range []string{"five-hour", "weekly"} {
					requireCodexIdle(t, windows[id], "provider_reset", resetAt)
				}
				requireCodexCycleCounts(t, service, 2, 2*(i+1))
			}
			inspect(resumeStart+2*60_000, resumeStart, resumeStart, pair.fiveHour, pair.weekly, 120)
			windows := queryQuotaLifecycleWindows(t, service, false)
			five := requireCodexActive(t, windows["five-hour"], resumeStart, resumeStart+codexFiveHourSeconds*1000, "exact")
			week := requireCodexActive(t, windows["weekly"], resumeStart, resumeStart+codexWeekSeconds*1000, "exact")
			if five.ParentCycleID == nil || *five.ParentCycleID != week.ID {
				t.Fatalf("resumed 5h parent = %v, want weekly cycle %d", five.ParentCycleID, week.ID)
			}
			for _, id := range []string{"five-hour", "weekly"} {
				if prev := windows[id].PreviousCycle; prev == nil || prev.EndReason != "provider_reset" || prev.ActualEndMS == nil || *prev.ActualEndMS != resetAt {
					t.Fatalf("%s lost old provider_reset: %+v", id, prev)
				}
			}
			requireCodexCycleCounts(t, service, 4, 6)
		})
	}
}

func TestCodexZeroHeaderSurvivesIdleDriftBeforePrecisionUpgrade(t *testing.T) {
	const start = quotaLifecycleBaseMS
	const end = start + codexFiveHourSeconds*1000
	service := newQuotaSnapshotTestService(t, start+quotaLifecycleHourMS)
	writeCodexFiveHourHeader(t, service, start, start, 0, new(float64(codexFiveHourSeconds)))
	first := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], start, end, "derived")
	writeCodexInspectionWindows(t, service, start+20_000,
		codexInspectionWindow("five-hour", start+20_000, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
	if cycle := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], start, end, "derived"); cycle.ID != first.ID {
		t.Fatalf("idle drift changed cycle ID: got %d want %d", cycle.ID, first.ID)
	}
	writeCodexInspectionWindows(t, service, start+120_000,
		codexInspectionWindow("five-hour", start, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds-120))))
	if cycle := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], start, end, "exact"); cycle.ID != first.ID {
		t.Fatalf("precision upgrade changed cycle ID: got %d want %d", cycle.ID, first.ID)
	}
	requireCodexCycleCounts(t, service, 1, 1)
}

func TestCodexIdleInspectionSkewAndScopedWindows(t *testing.T) {
	const base = quotaLifecycleBaseMS
	for _, tc := range []struct {
		name       string
		offsetMS   int64
		resetAfter *float64
		wantActive bool
	}{
		{name: "fast host five minutes", offsetMS: 300_000, resetAfter: new(float64(codexFiveHourSeconds - 30))},
		{name: "slow host ninety seconds without remaining seconds", offsetMS: -90_000},
		{name: "slow host ninety seconds with remaining seconds", offsetMS: -90_000, resetAfter: new(float64(codexFiveHourSeconds))},
		{name: "slow host cannot discredit anchored zero", offsetMS: -90_000, resetAfter: new(float64(codexFiveHourSeconds - 120)), wantActive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, base+quotaLifecycleHourMS)
			writeCodexInspectionWindows(t, service, base+tc.offsetMS,
				codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, tc.resetAfter),
				codexInspectionWindow("code-review-five-hour", base, codexFiveHourSeconds, 0, tc.resetAfter),
				codexInspectionWindow("codex-spark-five-hour-0", base, codexFiveHourSeconds, 0, tc.resetAfter))
			windows := queryQuotaLifecycleWindows(t, service, false)
			for id, scope := range map[string]string{
				"five-hour": codexquota.MainScopeKey, "code-review-five-hour": codexquota.CodeReviewScopeKey,
				"spark-five-hour-0": "",
			} {
				window := windows[id]
				if window.ModelScopeKey != scope {
					t.Fatalf("%s: model scope = %q want %q (windows: %#v)", id, window.ModelScopeKey, scope, windows)
				}
				if id == "spark-five-hour-0" && (window.ModelScopeKind != "models" || len(window.ModelIDs) != 1 || window.ModelIDs[0] != codexquota.SparkModelID) {
					t.Fatalf("Spark model scope lost: %#v", window)
				}
				if tc.wantActive {
					requireCodexActive(t, window, base, base+codexFiveHourSeconds*1000, "exact")
				} else {
					requireCodexIdle(t, window, "", 0)
				}
			}
			if tc.wantActive {
				requireCodexCycleCounts(t, service, 3, 0)
				// Later conflicting exact evidence cannot treat a verified zero
				// cycle as legacy idle history and silently move its boundary.
				writeCodexInspectionWindows(t, service, base+5*60_000,
					codexInspectionWindow("five-hour", base+3*60_000, codexFiveHourSeconds, 10, nil))
				current := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
				requireCodexActive(t, current, base, base+codexFiveHourSeconds*1000, "exact")
				requireCodexCycleCounts(t, service, 3, 0)
			} else {
				requireCodexCycleCounts(t, service, 0, 3)
			}
		})
	}
}

func TestCodexLateIdleInspectionDoesNotLookLikeCounterDiscontinuity(t *testing.T) {
	const base = quotaLifecycleBaseMS
	end := base + codexFiveHourSeconds*1000
	service := newQuotaSnapshotTestService(t, end+quotaLifecycleHourMS)
	writeCodexFiveHourHeader(t, service, base+60_000, base, 60, nil)
	writeCodexFiveHourHeader(t, service, base+180_000, base, 62, nil)
	lateAt := base + 120_000
	writeCodexInspectionWindows(t, service, lateAt,
		codexInspectionWindow("five-hour", lateAt, codexFiveHourSeconds, 0, nil))
	if current := queryQuotaLifecycleWindows(t, service, false)["five-hour"].CurrentCycle; current == nil || !current.ForecastEligible {
		t.Fatalf("out-of-order idle inspection suppressed forecast (#1534): %+v", current)
	}
	writeCodexInspectionWindows(t, service, end,
		codexInspectionWindow("five-hour", end, codexFiveHourSeconds, 0, nil))
	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	requireCodexIdle(t, window, "scheduled", end)
	if !window.PreviousCycle.ForecastEligible {
		t.Fatalf("idle view marked a scheduled cycle discontinuous: %+v", window.PreviousCycle)
	}
	requireCodexCycleCounts(t, service, 1, 2)
}

func TestCodexStableEvidenceRepairsLegacyIdleCycleInPlace(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const newStart = base + quotaLifecycleHourMS
	const newEnd = newStart + codexWeekSeconds*1000
	for _, prior := range []string{"none", "key collision", "overlap fence"} {
		t.Run(prior, func(t *testing.T) {
			// The legacy writer attached idle polls and copied the first reset
			// time into later snapshots.
			service := newQuotaSnapshotTestService(t, base+8*quotaLifecycleHourMS)
			for _, at := range []int64{base, base + 5*60_000} {
				writeCodexInspectionWindows(t, service, at, codexInspectionWindow("weekly", at, codexWeekSeconds, 0, nil))
			}
			db := service.store.SQLDB()
			var legacyID, activationID int64
			if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
				scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
				first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
				select activation_id, 'legacy-idle', 'active', ?, ?, ?, ?, 'exact', min(observation_id), max(observation_id), ?, ?
				from account_quota_snapshots returning id, activation_id`, base, base+codexWeekSeconds*1000, base,
				codexWeekSeconds, base, base+5*60_000).Scan(&legacyID, &activationID); err != nil {
				t.Fatalf("seed legacy cycle: %v", err)
			}
			if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'exact', cycle_start_ms = ?, cycle_end_ms = ?`,
				legacyID, base, base+codexWeekSeconds*1000); err != nil {
				t.Fatalf("seed legacy snapshots: %v", err)
			}
			key := fmt.Sprintf("%d:%d:%d", newStart, newEnd, codexWeekSeconds)
			if prior != "none" {
				priorEnd := base - quotaLifecycleHourMS
				if prior == "overlap fence" {
					priorEnd = newStart + 10*60_000
				}
				if _, err := db.Exec(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
					scheduled_start_ms, scheduled_end_ms, actual_start_ms, actual_end_ms, duration_seconds,
					boundary_accuracy, end_reason, created_at_ms, updated_at_ms)
					values (?, ?, 'closed', ?, ?, ?, ?, ?, 'exact', 'scheduled', ?, ?)`, activationID, key,
					newStart, newEnd, base-quotaLifecycleDayMS, priorEnd, codexWeekSeconds, base-quotaLifecycleDayMS, priorEnd); err != nil {
					t.Fatalf("seed closed cycle: %v", err)
				}
			}
			window := queryQuotaLifecycleWindows(t, service, false)["weekly"]
			if cycle := window.CurrentCycle; cycle == nil || cycle.ID != legacyID || cycle.State != "provisional" || cycle.BoundaryAccuracy != "unknown" {
				t.Fatalf("missed legacy multi-poll provisional cycle: %+v", cycle)
			}

			firstChildStart := base + 30*60_000
			secondChildStart := firstChildStart + 6*quotaLifecycleHourMS
			writeCodexFiveHourHeader(t, service, firstChildStart+60_000, firstChildStart, 5, nil)
			firstChild := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], firstChildStart, firstChildStart+codexFiveHourSeconds*1000, "exact")
			writeCodexFiveHourHeader(t, service, secondChildStart+60_000, secondChildStart, 5, nil)
			if _, err := db.Exec(`update account_quota_cycles set parent_cycle_id = ? where id = ?`, legacyID, firstChild.ID); err != nil {
				t.Fatalf("seed historical link to legacy weekly cycle: %v", err)
			}
			at := secondChildStart + 120_000
			writeCodexInspectionWindows(t, service, at, codexInspectionWindow("weekly", newStart, codexWeekSeconds, 10, nil))
			windows := queryQuotaLifecycleWindows(t, service, false)
			if prior == "overlap fence" {
				if current := requireCodexActive(t, windows["weekly"], base, base+codexWeekSeconds*1000, "exact"); current.ID != legacyID {
					t.Fatalf("blocked repair changed weekly ID: %+v", current)
				}
				requireCodexCycleCounts(t, service, 4, 0)
				return
			}
			current := requireCodexActive(t, windows["weekly"], newStart, newEnd, "exact")
			if current.ID != legacyID {
				t.Fatalf("repair replaced cycle: got %d want %d", current.ID, legacyID)
			}
			var storedKey string
			var firstObservedAt, lastObservedAt int64
			if err := db.QueryRow(`select c.provider_cycle_key, f.observed_at_ms, l.observed_at_ms
				from account_quota_cycles c join account_quota_observations f on f.id = c.first_observation_id
				join account_quota_observations l on l.id = c.last_observation_id where c.id = ?`, legacyID).
				Scan(&storedKey, &firstObservedAt, &lastObservedAt); err != nil || firstObservedAt != at || lastObservedAt != at {
				t.Fatalf("repair observations = %d / %d want %d: %v", firstObservedAt, lastObservedAt, at, err)
			}
			cycleCount := 3
			if prior == "key collision" {
				cycleCount++
				if !strings.HasPrefix(storedKey, key+":observation:") {
					t.Fatalf("repair did not resolve existing key %q: got %q", key, storedKey)
				}
			} else if storedKey != key {
				t.Fatalf("repaired key = %q want %q", storedKey, key)
			}
			var historicalParent sql.NullInt64
			if err := db.QueryRow(`select parent_cycle_id from account_quota_cycles where id = ?`, firstChild.ID).Scan(&historicalParent); err != nil || historicalParent.Valid {
				t.Fatalf("old child link outside the corrected weekly start survived: %+v err=%v", historicalParent, err)
			}
			if child := windows["five-hour"].CurrentCycle; child == nil || child.ParentCycleID == nil || *child.ParentCycleID != legacyID {
				t.Fatalf("active child didn't retain corrected weekly parent %d: %+v", legacyID, child)
			}
			requireCodexCycleCounts(t, service, cycleCount, 2)
		})
	}
}

func TestCodexRestoresAnchoredZeroAcrossModeChange(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const end = base + codexFiveHourSeconds*1000
	service := newQuotaSnapshotTestService(t, base+quotaLifecycleHourMS)
	writeCodexInspectionWindows(t, service, base-90_000,
		codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds-120))))
	initial := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], base, end, "exact")
	rolling := WindowInput{
		ProviderWindowID: "five-hour", WindowKind: "five_hour", WindowMode: "rolling",
		ModelScopeKind: "family", ModelScopeKey: codexquota.MainScopeKey,
		BoundaryAccuracy: "estimated", DurationSeconds: new(codexFiveHourSeconds), UsedPercent: new(1.0),
	}
	if _, err := service.Write(context.Background(), WriteRequest{Entries: []WriteEntry{
		quotaLifecycleWriteEntryWithObservation("partial", "inspection", "rolling", "codex:rate-limits", base+60_000, []WindowInput{rolling}),
	}}); err != nil {
		t.Fatalf("write mode change: %v", err)
	}
	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	if window.CurrentCycle != nil || window.PreviousCycle != nil {
		t.Fatalf("mode change leaked cycle history into idle view: %#v", window)
	}
	writeCodexInspectionWindows(t, service, base+120_000,
		codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds-120))))
	restored := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], base, end, "exact")
	if restored.ID != initial.ID {
		t.Fatalf("marked key didn't restore with unmarked boundary: got %d, want %d", restored.ID, initial.ID)
	}
	requireCodexCycleCounts(t, service, 1, 0)
}

func TestCodexFirstCallAfterEarlierInspectionCommitOpensCycleInBothOrders(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const scheduledEnd = base + codexFiveHourSeconds*1000
	for _, tc := range []struct {
		name             string
		inspectionFirst  bool
		inspectionOffset int64
	}{
		{name: "same-ms inspection before header", inspectionFirst: true, inspectionOffset: 0},
		{name: "same-ms header before inspection", inspectionFirst: false, inspectionOffset: 0},
		{name: "later inspection before earlier header", inspectionFirst: true, inspectionOffset: 2_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, scheduledEnd+quotaLifecycleHourMS)
			writeCodexFiveHourHeader(t, service, base+60_000, base, 80, nil)

			requestAt := scheduledEnd + 120_000
			providerStart := requestAt + 5_000
			inspectionAt := requestAt + tc.inspectionOffset
			if tc.inspectionFirst {
				writeCodexInspectionWindows(t, service, inspectionAt,
					codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
				requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "scheduled", scheduledEnd)
				writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
			} else {
				writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
				writeCodexInspectionWindows(t, service, inspectionAt,
					codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
			}

			window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
			cycle := requireCodexActive(t, window, requestAt, providerStart+codexFiveHourSeconds*1000, "exact")
			if cycle.ScheduledStartMS == nil || *cycle.ScheduledStartMS != providerStart {
				t.Fatalf("scheduled start = %v, want %d", cycle.ScheduledStartMS, providerStart)
			}
			if window.PreviousCycle == nil || window.PreviousCycle.EndReason != "scheduled" ||
				window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != scheduledEnd {
				t.Fatalf("unexpected previous cycle: %+v", window.PreviousCycle)
			}
		})
	}
}

func TestCodexStartCycleAfterIdleRejectsStaleAndOverlappingScheduledBoundaries(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const scheduledEnd = base + codexFiveHourSeconds*1000
	service := newQuotaSnapshotTestService(t, scheduledEnd+2*quotaLifecycleHourMS)
	writeCodexFiveHourHeader(t, service, base+60_000, base, 80, nil)
	writeCodexInspectionWindows(t, service, scheduledEnd+60_000,
		codexInspectionWindow("five-hour", scheduledEnd+60_000, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
	requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "scheduled", scheduledEnd)

	// Stale inspection still reporting the closed cycle's reset_at = scheduledEnd
	// must stay unattached and must not reopen the expired cycle.
	writeCodexInspectionWindows(t, service, scheduledEnd+120_000,
		codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, nil))
	requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "scheduled", scheduledEnd)

	// A boundary whose start overlaps the closed scheduled predecessor by more
	// than boundary jitter must also be rejected rather than creating overlapping ranges.
	overlapStart := scheduledEnd - 10*60_000
	writeCodexInspectionWindows(t, service, scheduledEnd+180_000,
		codexInspectionWindow("five-hour", overlapStart, codexFiveHourSeconds, 5, nil))
	requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "scheduled", scheduledEnd)

	// Slow host with high prior usage (80%) near scheduled expiry must neither
	// close early as scheduled nor misclassify as early_reset/provider_reset,
	// while negative-jitter provisional samples after expiry keep no-rollover.
	skewService := newQuotaSnapshotTestService(t, scheduledEnd+quotaLifecycleHourMS)
	writeCodexInspectionWindows(t, skewService, base+60_000,
		codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 80, new(float64(codexFiveHourSeconds-60))),
		codexInspectionWindow("weekly", base, codexWeekSeconds, 40, new(float64(codexWeekSeconds-60))))
	// Observed before scheduledEnd, derived start past scheduledEnd -> must NOT close early or early_reset.
	writeCodexInspectionWindows(t, skewService, scheduledEnd-10_000,
		codexInspectionWindow("five-hour", scheduledEnd+20_000, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
		codexInspectionWindow("weekly", base, codexWeekSeconds, 40, new(float64(codexWeekSeconds-(codexFiveHourSeconds-10)))))
	requireCodexActive(t, queryQuotaLifecycleWindows(t, skewService, false)["five-hour"], base, scheduledEnd, "exact")
	// Observed past scheduledEnd, derived start past scheduledEnd -> closes scheduled and preserves forecast eligibility.
	writeCodexInspectionWindows(t, skewService, scheduledEnd+10_000,
		codexInspectionWindow("five-hour", scheduledEnd+10_000, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
		codexInspectionWindow("weekly", base, codexWeekSeconds, 40, new(float64(codexWeekSeconds-(codexFiveHourSeconds+10)))))
	closed := queryQuotaLifecycleWindows(t, skewService, false)["five-hour"]
	requireCodexIdle(t, closed, "scheduled", scheduledEnd)
	if !closed.PreviousCycle.ForecastEligible {
		t.Fatalf("scheduled previous cycle lost forecast eligibility after slow-clock skew: %+v", closed.PreviousCycle)
	}
}

func TestCodexFirstFiveHourCallAfterEarlyAndProviderResetRetainsRequestStart(t *testing.T) {
	const base = quotaLifecycleBaseMS
	for _, providerReset := range []bool{false, true} {
		name := "early_reset"
		if providerReset {
			name = "provider_reset"
		}
		t.Run(name, func(t *testing.T) {
			resetAt := base + 2*quotaLifecycleHourMS
			requestAt := resetAt + quotaLifecycleHourMS
			providerStart := requestAt + 5_000
			service := newQuotaSnapshotTestService(t, requestAt+quotaLifecycleHourMS)
			if providerReset {
				writeCodexInspectionWindows(t, service, base+quotaLifecycleHourMS,
					codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 60, new(float64(codexFiveHourSeconds-3600))),
					codexInspectionWindow("weekly", base, codexWeekSeconds, 40, new(float64(codexWeekSeconds-3600))))
				writeCodexInspectionWindows(t, service, resetAt,
					codexInspectionWindow("five-hour", resetAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
					codexInspectionWindow("weekly", resetAt, codexWeekSeconds, 0, new(float64(codexWeekSeconds))))
			} else {
				writeCodexInspectionWindows(t, service, base+quotaLifecycleHourMS,
					codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 60, new(float64(codexFiveHourSeconds-3600))))
				writeCodexInspectionWindows(t, service, resetAt,
					codexInspectionWindow("five-hour", resetAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
			}
			requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], name, resetAt)

			writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
			window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
			cycle := requireCodexActive(t, window, requestAt, providerStart+codexFiveHourSeconds*1000, "exact")
			if cycle.ScheduledStartMS == nil || *cycle.ScheduledStartMS != providerStart {
				t.Fatalf("scheduled start = %v, want %d", cycle.ScheduledStartMS, providerStart)
			}
			if window.PreviousCycle == nil || window.PreviousCycle.EndReason != name {
				t.Fatalf("lost previous %s: %+v", name, window.PreviousCycle)
			}
		})
	}
}

func TestCodexRepairPrecedesUpgradeAndPersistsAnchoredZeroMarker(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const newStart = base + quotaLifecycleHourMS
	const newEnd = newStart + codexFiveHourSeconds*1000

	t.Run("derived legacy idle repaired before exact accuracy upgrade", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, base+3*quotaLifecycleHourMS)
		for _, at := range []int64{base, base + 5*60_000} {
			writeCodexInspectionWindows(t, service, at, codexInspectionWindow("five-hour", at, codexFiveHourSeconds, 0, nil))
		}
		db := service.store.SQLDB()
		var legacyID int64
		if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
			scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
			first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
			select activation_id, 'legacy-derived-idle', 'active', ?, ?, ?, ?, 'derived', min(observation_id), max(observation_id), ?, ?
			from account_quota_snapshots returning id`,
			base, base+codexFiveHourSeconds*1000, base, codexFiveHourSeconds, base, base+5*60_000).Scan(&legacyID); err != nil {
			t.Fatalf("seed legacy derived cycle: %v", err)
		}
		if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'derived', cycle_start_ms = ?, cycle_end_ms = ?`,
			legacyID, base, base+codexFiveHourSeconds*1000); err != nil {
			t.Fatalf("seed legacy snapshots: %v", err)
		}
		at := newStart + 5*60_000
		writeCodexInspectionWindows(t, service, at, codexInspectionWindow("five-hour", newStart, codexFiveHourSeconds, 10, nil))
		current := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], newStart, newEnd, "exact")
		if current.ID != legacyID {
			t.Fatalf("cycle ID changed: got %d want %d", current.ID, legacyID)
		}
		var storedKey string
		var firstObservedAt int64
		if err := db.QueryRow(`select c.provider_cycle_key, o.observed_at_ms
			from account_quota_cycles c join account_quota_observations o on o.id = c.first_observation_id where c.id = ?`, legacyID).
			Scan(&storedKey, &firstObservedAt); err != nil || storedKey != fmt.Sprintf("%d:%d:%d", newStart, newEnd, codexFiveHourSeconds) || firstObservedAt != at {
			t.Fatalf("legacy derived cycle was not repaired cleanly: key=%q firstObservedAt=%d err=%v", storedKey, firstObservedAt, err)
		}
		requireCodexCycleCounts(t, service, 1, 2)
	})

	t.Run("matching anchored zero inspection promotes legacy exact idle cycle", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, base+quotaLifecycleHourMS)
		writeCodexInspectionWindows(t, service, base, codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, nil))
		db := service.store.SQLDB()
		var legacyID int64
		if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
			scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
			first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
			select activation_id, ?, 'active', ?, ?, ?, ?, 'exact', min(observation_id), max(observation_id), ?, ?
			from account_quota_snapshots returning id`,
			fmt.Sprintf("%d:%d:%d", base, base+codexFiveHourSeconds*1000, codexFiveHourSeconds),
			base, base+codexFiveHourSeconds*1000, base, codexFiveHourSeconds, base, base).Scan(&legacyID); err != nil {
			t.Fatalf("seed legacy exact cycle: %v", err)
		}
		if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'exact'`, legacyID); err != nil {
			t.Fatalf("attach legacy snapshot: %v", err)
		}
		// Before anchored-zero confirmation, read-side treats it as provisional.
		if c := queryQuotaLifecycleWindows(t, service, false)["five-hour"].CurrentCycle; c == nil || c.State != "provisional" {
			t.Fatalf("expected legacy exact idle cycle to read as provisional, got %+v", c)
		}
		// Slow-clock inspection within ±60s jitter whose reset_after_seconds proves 120s elapsed.
		writeCodexInspectionWindows(t, service, base+30_000,
			codexInspectionWindow("five-hour", base+20_000, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds-120))))
		current := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], base, base+codexFiveHourSeconds*1000, "exact")
		if current.ID != legacyID {
			t.Fatalf("cycle ID changed: got %d want %d", current.ID, legacyID)
		}
	})

	t.Run("repair rolls back atomically on mid-transaction DB failure", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, base+3*quotaLifecycleHourMS)
		writeCodexInspectionWindows(t, service, base, codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, nil))
		db := service.store.SQLDB()
		var legacyID int64
		if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
			scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
			first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
			select activation_id, 'legacy-rollback', 'active', ?, ?, ?, ?, 'exact', min(observation_id), max(observation_id), ?, ?
			from account_quota_snapshots returning id`,
			base, base+codexFiveHourSeconds*1000, base, codexFiveHourSeconds, base, base).Scan(&legacyID); err != nil {
			t.Fatalf("seed legacy rollback cycle: %v", err)
		}
		if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'exact'`, legacyID); err != nil {
			t.Fatalf("attach legacy snapshot: %v", err)
		}
		triggerSQL := fmt.Sprintf(`create trigger fail_repair_cycle_update before update on account_quota_cycles
			when new.scheduled_start_ms = %d
			begin select raise(abort, 'injected repair failure'); end`, newStart)
		if _, err := db.Exec(triggerSQL); err != nil {
			t.Fatalf("create trigger: %v", err)
		}
		account := quotaSnapshotTestAccount()
		err := service.WriteCodexInspectionResult(context.Background(), model.CodexInspectionResult{
			ID: newStart + 5*60_000, Provider: "codex", PlanType: "plus", CreatedAtMS: newStart + 5*60_000,
			FileName: account.AuthFileSnapshot, AuthIndex: account.AuthIndex, AccountSnapshot: account.AccountSnapshot,
			StatusCode: new(http.StatusOK), QuotaInventoryObserved: true,
			QuotaWindows: []model.CodexInspectionQuotaWindow{
				codexInspectionWindow("five-hour", newStart, codexFiveHourSeconds, 10, nil),
			},
		})
		if err == nil {
			t.Fatalf("expected injected repair failure")
		}
		var attachedCount int
		var storedKey string
		if err := db.QueryRow(`select provider_cycle_key, (select count(*) from account_quota_snapshots where cycle_id = ?)
			from account_quota_cycles where id = ?`, legacyID, legacyID).Scan(&storedKey, &attachedCount); err != nil || storedKey != "legacy-rollback" || attachedCount != 1 {
			t.Fatalf("repair did not roll back cleanly: key=%q attached=%d err=%v", storedKey, attachedCount, err)
		}
	})
}

func TestCodexIdleViewMarksDiscontinuousPreviousCycleIneligible(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const end = base + codexFiveHourSeconds*1000
	service := newQuotaSnapshotTestService(t, end+quotaLifecycleHourMS)
	// Build a scheduled cycle that suffered an internal counter drop (50% -> 10% -> 20%)
	// by attaching a mid-cycle lower sample inside the same boundary.
	writeCodexFiveHourHeader(t, service, base+60_000, base, 50, nil)
	writeCodexFiveHourHeader(t, service, base+120_000, base, 55, nil)
	db := service.store.SQLDB()
	var cycleID int64
	if err := db.QueryRow(`select id from account_quota_cycles limit 1`).Scan(&cycleID); err != nil {
		t.Fatalf("find cycle: %v", err)
	}
	// Seed a confirmed drop inside the closed cycle to exercise #1534 discontinuity while idle.
	if _, err := db.Exec(`update account_quota_snapshots set used_percent = 10, remaining_percent = 90 where observed_at_ms = ?`, base+120_000); err != nil {
		t.Fatalf("seed counter drop: %v", err)
	}
	writeCodexInspectionWindows(t, service, end+60_000,
		codexInspectionWindow("five-hour", end+60_000, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
	window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
	requireCodexIdle(t, window, "scheduled", end)
	if window.PreviousCycle.ForecastEligible {
		t.Fatalf("discontinuous scheduled previous cycle remained forecast eligible while idle: %+v", window.PreviousCycle)
	}
}

func TestCodexHistoricalResponseHeaderCannotReopenClosedResetOrPriorActivation(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const resetAt = base + 2*quotaLifecycleHourMS
	const oldFiveEnd = base + codexFiveHourSeconds*1000

	t.Run("pre-reset late header and jittered/stale old geometry stay unattached", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, resetAt+quotaLifecycleHourMS)
		writeCodexInspectionWindows(t, service, base+quotaLifecycleHourMS,
			codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 60, new(float64(codexFiveHourSeconds-3600))),
			codexInspectionWindow("weekly", base, codexWeekSeconds, 40, new(float64(codexWeekSeconds-3600))))
		writeCodexInspectionWindows(t, service, resetAt,
			codexInspectionWindow("five-hour", resetAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
			codexInspectionWindow("weekly", resetAt, codexWeekSeconds, 0, new(float64(codexWeekSeconds))))
		requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "provider_reset", resetAt)
		requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["weekly"], "provider_reset", resetAt)

		// Path A: late pre-reset response_header for old 5h and weekly geometry.
		account := quotaSnapshotTestAccount()
		if err := service.WriteUsageEvents(context.Background(), []usage.Event{{
			TimestampMS: resetAt - 5*60_000, Provider: "codex", Model: "gpt-5.6-sol", AnalyticsModel: "gpt-5.6-sol",
			AuthFileSnapshot: account.AuthFileSnapshot, AuthProviderSnapshot: "codex", AuthIndex: account.AuthIndex,
			AccountSnapshot: account.AccountSnapshot, RequestID: "codex-late-pre-reset",
			ResponseMetadata: &usage.ResponseHeaderMetadata{Quota: &usage.HeaderQuotaMetadata{
				PlanType: "plus",
				Primary: &usage.HeaderQuotaWindow{
					UsedPercent: new(80.0), ResetAtMS: oldFiveEnd, WindowMinutes: new(300.0),
				},
				Secondary: &usage.HeaderQuotaWindow{
					UsedPercent: new(45.0), ResetAtMS: base + codexWeekSeconds*1000, WindowMinutes: new(10080.0),
				},
			}},
		}}); err != nil {
			t.Fatalf("write late pre-reset header: %v", err)
		}
		// Path A-jitter: +10s jittered pre-reset header must not shrink predecessor or reopen.
		writeCodexFiveHourHeader(t, service, resetAt-4*60_000, base+10_000, 82, nil)
		// Path B: forward stale cached inspection still reporting old geometry.
		writeCodexInspectionWindows(t, service, resetAt+5*60_000,
			codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 60, nil),
			codexInspectionWindow("weekly", base, codexWeekSeconds, 40, nil))
		// Next idle inspection must NOT trigger a second bogus reset or overwrite real PreviousCycle.
		writeCodexInspectionWindows(t, service, resetAt+10*60_000,
			codexInspectionWindow("five-hour", resetAt+10*60_000, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
			codexInspectionWindow("weekly", resetAt+10*60_000, codexWeekSeconds, 0, new(float64(codexWeekSeconds))))

		windows := queryQuotaLifecycleWindows(t, service, false)
		requireCodexIdle(t, windows["five-hour"], "provider_reset", resetAt)
		requireCodexIdle(t, windows["weekly"], "provider_reset", resetAt)
		if windows["five-hour"].PreviousCycle.ActualStartMS != base || windows["weekly"].PreviousCycle.ActualStartMS != base {
			t.Fatalf("real previous cycle was overwritten: 5h=%+v weekly=%+v", windows["five-hour"].PreviousCycle, windows["weekly"].PreviousCycle)
		}
	})

	t.Run("late header from prior deactivated generation cannot open new idle activation", func(t *testing.T) {
		service := newQuotaSnapshotTestService(t, base+4*quotaLifecycleHourMS)
		writeCodexInspectionWindows(t, service, base+60_000,
			codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 25, new(float64(codexFiveHourSeconds-60))))
		// Two consecutive complete observations omitting five-hour deactivate generation 1.
		writeCodexInspectionWindows(t, service, base+10*60_000,
			codexInspectionWindow("weekly", base, codexWeekSeconds, 10, new(float64(codexWeekSeconds-600))))
		writeCodexInspectionWindows(t, service, base+20*60_000,
			codexInspectionWindow("weekly", base, codexWeekSeconds, 10, new(float64(codexWeekSeconds-1200))))
		// Generation 2 reappears idle with 0% sliding inspection.
		reactivateAt := base + 30*60_000
		writeCodexInspectionWindows(t, service, reactivateAt,
			codexInspectionWindow("five-hour", reactivateAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
			codexInspectionWindow("weekly", base, codexWeekSeconds, 10, new(float64(codexWeekSeconds-1800))))
		requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "", 0)

		// Late header from generation 1 (observed before deactivation) must stay unattached.
		writeCodexFiveHourHeader(t, service, base+5*60_000, base+4*60_000, 30, nil)
		requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "", 0)
	})

	t.Run("late header whose cycle already expired before latest watermark stays unattached", func(t *testing.T) {
		const laterAt = oldFiveEnd + 2*quotaLifecycleHourMS
		service := newQuotaSnapshotTestService(t, laterAt+quotaLifecycleHourMS)
		writeCodexInspectionWindows(t, service, laterAt,
			codexInspectionWindow("five-hour", laterAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
		requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "", 0)
		// Late header from a much earlier already-expired window must not open active.
		writeCodexFiveHourHeader(t, service, base+60_000, base, 5, nil)
		requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "", 0)
	})
}

func TestCodexLateFirstCallRepairsLegacyProvisionalCycleInBothOrders(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const requestAt = base + quotaLifecycleHourMS
	const providerStart = requestAt + 5_000
	const providerEnd = providerStart + codexFiveHourSeconds*1000
	const inspectionAt = requestAt + 2_000

	seedLegacy := func(t *testing.T) (*Service, int64) {
		t.Helper()
		service := newQuotaSnapshotTestService(t, requestAt+quotaLifecycleHourMS)
		writeCodexInspectionWindows(t, service, base, codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, nil))
		db := service.store.SQLDB()
		var legacyID int64
		if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
			scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
			first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
			select activation_id, 'legacy-idle-order', 'active', ?, ?, ?, ?, 'exact', min(observation_id), max(observation_id), ?, ?
			from account_quota_snapshots returning id`,
			base, base+codexFiveHourSeconds*1000, base, codexFiveHourSeconds, base, base).Scan(&legacyID); err != nil {
			t.Fatalf("seed legacy cycle: %v", err)
		}
		if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'exact'`, legacyID); err != nil {
			t.Fatalf("attach legacy snapshot: %v", err)
		}
		return service, legacyID
	}

	for _, inspectionFirst := range []bool{true, false} {
		name := "header_first"
		if inspectionFirst {
			name = "inspection_first"
		}
		t.Run(name, func(t *testing.T) {
			service, legacyID := seedLegacy(t)
			if inspectionFirst {
				writeCodexInspectionWindows(t, service, inspectionAt,
					codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
				writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
			} else {
				writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
				writeCodexInspectionWindows(t, service, inspectionAt,
					codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
			}
			cycle := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], requestAt, providerEnd, "exact")
			if cycle.ID != legacyID || cycle.ScheduledStartMS == nil || *cycle.ScheduledStartMS != providerStart {
				t.Fatalf("repaired cycle = %+v, want id=%d scheduledStart=%d", cycle, legacyID, providerStart)
			}
			requireCodexCycleCounts(t, service, 1, 2)
		})
	}
}

func TestCodexMatchingNormalClockAnchoredZeroPromotesLegacyIdleCycle(t *testing.T) {
	const base = quotaLifecycleBaseMS
	service := newQuotaSnapshotTestService(t, base+quotaLifecycleHourMS)
	writeCodexInspectionWindows(t, service, base, codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, nil))
	db := service.store.SQLDB()
	var legacyID int64
	if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
		scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
		first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
		select activation_id, ?, 'active', ?, ?, ?, ?, 'exact', min(observation_id), max(observation_id), ?, ?
		from account_quota_snapshots returning id`,
		fmt.Sprintf("%d:%d:%d", base, base+codexFiveHourSeconds*1000, codexFiveHourSeconds),
		base, base+codexFiveHourSeconds*1000, base, codexFiveHourSeconds, base, base).Scan(&legacyID); err != nil {
		t.Fatalf("seed legacy cycle: %v", err)
	}
	if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'exact'`, legacyID); err != nil {
		t.Fatalf("attach legacy snapshot: %v", err)
	}
	// Normal-clock anchored 0% inspection 3 minutes later (same boundary, elapsed > 60s).
	writeCodexInspectionWindows(t, service, base+3*60_000,
		codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds-180))))
	current := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], base, base+codexFiveHourSeconds*1000, "exact")
	if current.ID != legacyID {
		t.Fatalf("cycle ID changed: got %d want %d", current.ID, legacyID)
	}
}

func TestCodexNewCycleWithinJitterAfterQuickEarlyAndProviderResetOpensAndKeepsRequestStart(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const resetAt = base + 30_000
	const requestAt = base + 35_000
	const providerStart = base + 40_000
	const providerEnd = providerStart + codexFiveHourSeconds*1000

	for _, providerReset := range []bool{false, true} {
		name := "early_reset"
		if providerReset {
			name = "provider_reset"
		}
		t.Run(name, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, providerEnd)
			if providerReset {
				writeCodexInspectionWindows(t, service, base+5_000,
					codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 60, new(float64(codexFiveHourSeconds-5))),
					codexInspectionWindow("weekly", base, codexWeekSeconds, 40, new(float64(codexWeekSeconds-5))))
				writeCodexInspectionWindows(t, service, resetAt,
					codexInspectionWindow("five-hour", resetAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
					codexInspectionWindow("weekly", resetAt, codexWeekSeconds, 0, new(float64(codexWeekSeconds))))
			} else {
				writeCodexInspectionWindows(t, service, base+5_000,
					codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 60, new(float64(codexFiveHourSeconds-5))))
				writeCodexInspectionWindows(t, service, resetAt,
					codexInspectionWindow("five-hour", resetAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
			}
			requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], name, resetAt)

			// New cycle opens 40s after old start (within 60s of old scheduledEnd),
			// with both ObservedAtMS and CycleStartMS strictly after resetAt.
			writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
			window := queryQuotaLifecycleWindows(t, service, false)["five-hour"]
			cycle := requireCodexActive(t, window, requestAt, providerEnd, "exact")
			if cycle.ScheduledStartMS == nil || *cycle.ScheduledStartMS != providerStart {
				t.Fatalf("scheduled start = %v, want %d", cycle.ScheduledStartMS, providerStart)
			}
			if window.PreviousCycle == nil || window.PreviousCycle.EndReason != name ||
				window.PreviousCycle.ActualEndMS == nil || *window.PreviousCycle.ActualEndMS != resetAt {
				t.Fatalf("unexpected previous cycle: %+v", window.PreviousCycle)
			}
		})
	}
}

func TestCodexLateFirstCallWithinJitterConfirmsLegacyProvisionalCycleInBothOrders(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const requestAt = base + 20_000
	const providerStart = base + 25_000
	const inspectionAt = base + 22_000

	for _, tc := range []struct {
		name           string
		legacyAccuracy string
		wantStart      int64
		wantEnd        int64
	}{
		{name: "exact_legacy_within_jitter", legacyAccuracy: "exact", wantStart: base, wantEnd: base + codexFiveHourSeconds*1000},
		{name: "derived_legacy_upgraded_to_exact_within_jitter", legacyAccuracy: "derived", wantStart: requestAt, wantEnd: providerStart + codexFiveHourSeconds*1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, inspectionFirst := range []bool{true, false} {
				order := "header_first"
				if inspectionFirst {
					order = "inspection_first"
				}
				t.Run(order, func(t *testing.T) {
					service := newQuotaSnapshotTestService(t, base+quotaLifecycleHourMS)
					writeCodexInspectionWindows(t, service, base, codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 0, nil))
					db := service.store.SQLDB()
					var legacyID int64
					if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
						scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
						first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
						select activation_id, 'legacy-jitter-confirm', 'active', ?, ?, ?, ?, ?, min(observation_id), max(observation_id), ?, ?
						from account_quota_snapshots returning id`,
						base, base+codexFiveHourSeconds*1000, base, codexFiveHourSeconds, tc.legacyAccuracy, base, base).Scan(&legacyID); err != nil {
						t.Fatalf("seed legacy cycle: %v", err)
					}
					if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = ?`, legacyID, tc.legacyAccuracy); err != nil {
						t.Fatalf("attach legacy snapshot: %v", err)
					}
					if inspectionFirst {
						writeCodexInspectionWindows(t, service, inspectionAt,
							codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
						writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
					} else {
						writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
						writeCodexInspectionWindows(t, service, inspectionAt,
							codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
					}
					cycle := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], tc.wantStart, tc.wantEnd, "exact")
					if cycle.ID != legacyID {
						t.Fatalf("cycle ID changed: got %d want %d", cycle.ID, legacyID)
					}
					// One legacy snapshot + one confirmed response_header attached; one sliding inspection unattached.
					requireCodexCycleCounts(t, service, 1, 1)
				})
			}
		})
	}
}

func TestCodexJitteredStalePassiveInspectionCannotReopenQuickProviderReset(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const resetAt = base + 5_000
	service := newQuotaSnapshotTestService(t, base+quotaLifecycleHourMS)
	writeCodexInspectionWindows(t, service, base+1_000,
		codexInspectionWindow("five-hour", base, codexFiveHourSeconds, 60, new(float64(codexFiveHourSeconds-1))),
		codexInspectionWindow("weekly", base, codexWeekSeconds, 40, new(float64(codexWeekSeconds-1))))
	writeCodexInspectionWindows(t, service, resetAt,
		codexInspectionWindow("five-hour", resetAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))),
		codexInspectionWindow("weekly", resetAt, codexWeekSeconds, 0, new(float64(codexWeekSeconds))))
	requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], "provider_reset", resetAt)
	requireCodexIdle(t, queryQuotaLifecycleWindows(t, service, false)["weekly"], "provider_reset", resetAt)

	// Stale non-zero passive inspection arrives at T+15s with +10s jitter on old geometry:
	// even though T+10s > resetAt (T+5s), passive inspection must stay unattached.
	writeCodexInspectionWindows(t, service, base+15_000,
		codexInspectionWindow("five-hour", base+10_000, codexFiveHourSeconds, 60, nil),
		codexInspectionWindow("weekly", base+10_000, codexWeekSeconds, 40, nil))
	windows := queryQuotaLifecycleWindows(t, service, false)
	requireCodexIdle(t, windows["five-hour"], "provider_reset", resetAt)
	requireCodexIdle(t, windows["weekly"], "provider_reset", resetAt)
}

func TestCodexEqualAccuracyLegacyWithinJitterPullsActualStartInBothOrders(t *testing.T) {
	const base = quotaLifecycleBaseMS
	const legacyStart = base + 30_000
	const requestAt = base + 15_000
	const providerStart = base + 35_000
	const inspectionAt = base + 22_000

	for _, inspectionFirst := range []bool{true, false} {
		order := "header_first"
		if inspectionFirst {
			order = "inspection_first"
		}
		t.Run(order, func(t *testing.T) {
			service := newQuotaSnapshotTestService(t, base+quotaLifecycleHourMS)
			writeCodexInspectionWindows(t, service, base, codexInspectionWindow("five-hour", legacyStart, codexFiveHourSeconds, 0, nil))
			db := service.store.SQLDB()
			var legacyID int64
			if err := db.QueryRow(`insert into account_quota_cycles (activation_id, provider_cycle_key, state,
				scheduled_start_ms, scheduled_end_ms, actual_start_ms, duration_seconds, boundary_accuracy,
				first_observation_id, last_observation_id, created_at_ms, updated_at_ms)
				select activation_id, 'legacy-exact-skew', 'active', ?, ?, ?, ?, 'exact', min(observation_id), max(observation_id), ?, ?
				from account_quota_snapshots returning id`,
				legacyStart, legacyStart+codexFiveHourSeconds*1000, legacyStart, codexFiveHourSeconds, base, base).Scan(&legacyID); err != nil {
				t.Fatalf("seed legacy exact skew cycle: %v", err)
			}
			if _, err := db.Exec(`update account_quota_snapshots set cycle_id = ?, boundary_accuracy = 'exact'`, legacyID); err != nil {
				t.Fatalf("attach legacy snapshot: %v", err)
			}
			if inspectionFirst {
				writeCodexInspectionWindows(t, service, inspectionAt,
					codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
				writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
			} else {
				writeCodexFiveHourHeader(t, service, requestAt, providerStart, 0, nil)
				writeCodexInspectionWindows(t, service, inspectionAt,
					codexInspectionWindow("five-hour", inspectionAt, codexFiveHourSeconds, 0, new(float64(codexFiveHourSeconds))))
			}
			cycle := requireCodexActive(t, queryQuotaLifecycleWindows(t, service, false)["five-hour"], requestAt, legacyStart+codexFiveHourSeconds*1000, "exact")
			if cycle.ID != legacyID {
				t.Fatalf("cycle ID changed: got %d want %d", cycle.ID, legacyID)
			}
			requireCodexCycleCounts(t, service, 1, 1)
		})
	}
}
