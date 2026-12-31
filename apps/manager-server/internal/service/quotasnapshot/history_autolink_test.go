package quotasnapshot

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	quotasnapshotrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotasnapshot"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	lineage "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

// Runs the mutation after the bounded quota read but before Query's graph recheck.
type revokeAfterQuotaHistoryRead struct {
	quotasnapshotrepo.Repository
	revoke func()
}

func (r *revokeAfterQuotaHistoryRead) ListWindowStatesAsOf(ctx context.Context, key, provider string, from, until *int64) ([]model.AccountQuotaWindowState, error) {
	states, err := r.Repository.ListWindowStatesAsOf(ctx, key, provider, from, until)
	r.revoke()
	return states, err
}

func TestQueryHistoryAutolinkOnlyBorrowsProvenClosedQuotaCycle(t *testing.T) {
	const (
		base     = int64(1_750_000_000_000)
		minute   = int64(60_000)
		hour     = 60 * minute
		cutover  = base + 4*hour
		nowMS    = base + 6*hour
		provider = "antigravity"
		file     = "quota-autolink.json"
		account  = "alice@example.net"
	)
	ctx := context.Background()
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	t.Cleanup(func() { _ = st.Close() })
	svc := New(st)
	svc.now = func() time.Time { return time.UnixMilli(nowMS) }
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`insert into upgrade_operations(id,stage,domains_done,source_kind,source_version,
		source_fingerprint_before,source_fingerprint_after,backup_manifest_sha256,created_at_ms,updated_at_ms,verification)
		values(1,'complete','["source_copy","cpa_config"]','upgraded-legacy','v1.14.14','before','after','manifest',?,?,
		'{"targetMode":"managed","sourceFingerprint":"after","domains":["source_copy","cpa_config"],"observedAtMs":1750014400000}')`, cutover, cutover+1)
	exec(`insert into gateway_credential_identities(id,revision,lifecycle,created_at_ms,updated_at_ms)
		values('credential',1,'active',?,?)`, cutover, cutover)
	old := AccountTarget{AuthFileSnapshot: file, AuthProviderSnapshot: provider, AuthIndex: "abcd000000000001", AccountSnapshot: account}
	live := AccountTarget{AuthFileSnapshot: file, AuthProviderSnapshot: provider, AuthIndex: "abcd000000000002", AccountSnapshot: account}
	exec(`insert into gateway_credential_source_bindings(credential_id,runtime_identity,source_auth_id,auth_index,
		provider,physical_name,account_snapshot,first_seen_at_ms,last_seen_at_ms)
		values('credential','managed',?,?,?,?,?,?,?)`, file, live.AuthIndex, provider, file, account, cutover+1, cutover+1)
	for _, event := range []struct {
		id, index string
		at        int64
	}{
		{"old-first", old.AuthIndex, base},
		{"old-last", old.AuthIndex, base + 3*hour},
		{"new-first", live.AuthIndex, base + 5*hour},
	} {
		exec(`insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_provider_snapshot,
			auth_type,auth_index,auth_file_snapshot,account_snapshot,total_tokens,created_at_ms)
			values(?,?,'t','m',?,?,'oauth',?,?,?,1,?)`, event.id, event.at, provider, provider, event.index, file, account, event.at)
	}

	window := func(id, scope string, observed, start, end int64, used float64) WindowInput {
		return WindowInput{
			ProviderWindowID: id, WindowKind: "quota", WindowMode: "fixed", ModelScopeKind: scope,
			Source: "api_query", ObservedAtMS: observed, BoundaryAccuracy: "exact",
			CycleStartMS: &start, CycleEndMS: &end, DurationSeconds: new((end - start) / 1000), UsedPercent: &used,
		}
	}
	write := func(target AccountTarget, id string, at int64, windows ...WindowInput) {
		t.Helper()
		writeQuotaObservation(t, svc, WriteEntry{
			Provider: provider, Account: target,
			Observation: &ObservationInput{Source: "api_query", SourceObservationID: id, ObservedAtMS: at,
				InventoryScopeKey: "antigravity:quota-windows", InventoryMode: "partial"},
			Windows: windows,
		})
	}
	for _, age := range []struct {
		id                   string
		observed, start, end int64
	}{
		{"old-1", base + 30*minute, base, base + 2*hour},
		{"old-2", base + 2*hour + 10*minute, base + 2*hour, base + 5*hour},
	} {
		outsideStart := age.start
		if age.id == "old-1" {
			outsideStart -= hour
		}
		mismatch := window("scope-mismatch", "family", age.observed, age.start, age.end, 90)
		mismatch.ModelScopeKey = "gemini"
		write(old, age.id, age.observed,
			window("gemini-matched", "all", age.observed, age.start, age.end, 90),
			window("outside-era", "all", age.observed, outsideStart, age.end, 90),
			window("old-only", "all", age.observed, age.start, age.end, 90), mismatch)
	}
	query := func(target AccountTarget) map[string]Window {
		t.Helper()
		out, err := svc.Query(ctx, QueryRequest{NowMS: nowMS, IncludeInactive: true,
			Accounts: []QueryAccount{{RowKey: "live", Provider: provider, Account: target}}})
		if err != nil || len(out.Items) != 1 {
			t.Fatalf("quota query: %+v, %v", out, err)
		}
		return windowsByID(out.Items[0].Windows)
	}
	if got := query(live); len(got) != 0 {
		t.Fatalf("unlinked account should not show old quota: %+v", got)
	}

	history := lineage.New(st.CredentialLineage, svc.now)
	for step := 0; ; step++ {
		more, err := history.HistoryStep(ctx)
		if err != nil || step >= 8 {
			t.Fatalf("history scan did not converge: %v", err)
		}
		if !more {
			break
		}
	}
	status, err := history.HistoryStatus(ctx)
	if err != nil || len(status.Items) != 1 || status.Items[0].State != "auto_linked" {
		t.Fatalf("expected active history-only association: %+v, %v", status, err)
	}
	if got := query(live); len(got) != 0 {
		t.Fatalf("a history link must not fabricate windows without native snapshots: %+v", got)
	}

	observed, start, end := base+5*hour+10*minute, base+5*hour, base+9*hour
	write(live, "live-1", observed,
		window("gemini-matched", "all", observed, start, end, 17),
		window("outside-era", "all", observed, start, end, 17),
		window("scope-mismatch", "all", observed, start, end, 17))
	rowCounts := quotaTableRowCounts(t, db)
	linked := query(live)
	matched := linked["gemini-matched"]
	if matched.AccountingCycle == nil || matched.AccountingCycle.PreviousStartMS != nil || matched.AccountingCycle.PreviousEndMS != nil {
		t.Fatalf("native accounting must not borrow a history-only period: %+v", matched.AccountingCycle)
	}
	if len(linked) != 3 || linked["outside-era"].PreviousCycle != nil || linked["scope-mismatch"].PreviousCycle != nil ||
		matched.PreviousCycle == nil || !matched.PreviousCycle.HistoryOnly || matched.PreviousCycle.ForecastEligible ||
		matched.PreviousCycle.State != "closed" || matched.PreviousCycle.ActualStartMS != base ||
		matched.PreviousCycle.ActualEndMS == nil || *matched.PreviousCycle.ActualEndMS != base+2*hour {
		t.Fatalf("only the matching, bounded closed cycle should be borrowed: %+v", linked)
	}
	wrongProvider := live
	wrongProvider.AuthProviderSnapshot = "claude"
	if got := query(wrongProvider)["gemini-matched"].PreviousCycle; got != nil {
		t.Fatalf("conflicting provider evidence should disallow history: %+v", got)
	}

	original := st.QuotaSnapshots
	item := status.Items[0]
	revoked := false
	st.QuotaSnapshots = &revokeAfterQuotaHistoryRead{Repository: original, revoke: func() {
		t.Helper()
		if err := history.HistoryAction(ctx, "revoke", item.ID, item.Revision); err != nil {
			t.Fatal(err)
		}
		revoked = true
	}}
	during := query(live)
	st.QuotaSnapshots = original
	after := query(live)
	matched.PreviousCycle = nil
	linked["gemini-matched"] = matched
	if !revoked || !reflect.DeepEqual(during, linked) || !reflect.DeepEqual(after, linked) {
		t.Fatalf("only the borrowed cycle should disappear on concurrent or prior revoke; during=%+v after=%+v", during, after)
	}
	assertNoQuotaTableMutations(t, db, rowCounts)
}
