package usageevent

import (
	"context"
	"path/filepath"
	"testing"

	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func TestHistoryScopeRejectsUnscannedRowsAndStaleEvidence(t *testing.T) {
	ctx := context.Background()
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const file = "Old.json"
	from, until := int64(100), int64(120)
	for _, row := range []struct {
		label, file, snapshot, provider, index, account string
		at                                              int64
	}{
		{"exact-start", file, "", " Vertex ", " OLD ", "alice@example.test", from},
		{"exact-end", file, "vertex", "vertex-compat", "old", "alice@example.test", until},
		{"alias-other-account", file, "vertex-compat", "vertex", "old", "bob@example.test", until},
		{"source-other-account", "", "vertex", "vertex", "old", "carol@example.test", until},
		{"case-other-account", "old.json", "vertex", "vertex", "old", "eve@example.test", until},
		{"before-era", file, "vertex", "vertex", "old", "alice@example.test", from - 1},
		{"canonical", file, "vertex-compat", "vertex-compat", "New", "alice@example.test", until + 1},
		{"canonical-case-variant", file, "vertex-compat", "vertex-compat", "new", "bob@example.test", until + 1},
	} {
		exec(`insert into usage_events(event_hash, timestamp_ms, timestamp, model, provider, auth_provider_snapshot,
			auth_file_snapshot, auth_index, source, account_snapshot, header_trace_id, total_tokens, created_at_ms)
			values (?, ?, 't', 'm', ?, ?, ?, ?, ?, ?, ?, 10, ?)`,
			row.label, row.at, row.provider, row.snapshot, row.file, row.index, file, row.account, row.label, row.at)
	}
	exec(`insert into upgrade_credential_autolink_runs(file, usage_revision, binding_revision) values(?, 7, 5)`, file)
	exec(`insert into upgrade_credential_autolink_candidates(id, pair_key, provider, scope_provider, file_key, old_auth_index,
		new_auth_index, binding_id, binding_first_ms, account_mask, state, reason, old_calls, new_calls, old_tokens, new_tokens,
		old_first_ms, old_last_ms, new_first_ms, new_last_ms, evidence, revision)
		values('candidate', 'pair', 'vertex', 'vertex', 'file-key', 'old', 'new', 1, 121, 'masked', 'auto_eligible',
		'stable_account_match', 2, 1, 20, 10, ?, ?, 121, 121, '{"Version":1,"UsageRevision":7,"BindingRevision":5}', 1)`, from, until)
	exec(`insert into upgrade_credential_history_links(candidate_id, provenance_kind, status, created_at_ms, updated_at_ms)
		values('candidate', 'history_auto', 'active', 122, 122)`)

	repo := New(db)
	scope := CredentialScopeLocator{Provider: "vertex", AuthFile: file, AuthIndex: "old", HistoryKey: "pair", MinTimestampMS: &from, MaxTimestampMS: &until}
	check := func(want int64) {
		t.Helper()
		filter := AnalyticsFilter{FromMS: from - 1, ToMS: until + 2, CredentialScopes: CredentialScopeFilter{
			{AuthFile: file, AuthIndex: "New", MatchRawIndex: true}, scope,
		}}
		analytics, err := repo.AggregateWithFilter(ctx, filter)
		if err != nil || analytics.TotalCalls != want+1 {
			t.Fatalf("aggregate with original canonical tuple = %+v, %v; want %d", analytics, err, want+1)
		}
		conditions, args := filter.CredentialScopes.AppendProjectedEventConditions("p.", nil, nil)
		var projected int64
		err = db.QueryRowContext(ctx, `with projected as (
			select id as event_id, timestamp_ms, auth_file_snapshot, auth_index, auth_provider_snapshot, provider, source from usage_events
			union all select 9999, 115, 'Old.json', 'old', 'vertex', 'vertex', 'Old.json'
		) select count(*) from projected p where `+conditions[0], args...).Scan(&projected)
		if err != nil || projected != want+1 {
			t.Fatalf("projected calls = %d, %v; want %d", projected, err, want+1)
		}
		target := LatestAccountRequestQuery{Provider: scope.Provider, AuthFileSnapshot: file, AuthIndex: "old",
			HistoryKey: scope.HistoryKey, MinTimestampMS: &from, MaxTimestampMS: &until}
		requests, err := repo.RecentAccountRequests(ctx, []LatestAccountRequestQuery{target}, 10)
		if err != nil || int64(len(requests)) != want {
			t.Fatalf("recent = %+v, %v; want %d", requests, err, want)
		}
		buckets, err := repo.RecentAccountRequestBuckets(ctx, []LatestAccountRequestQuery{target, target}, from, until+1, 1000)
		var calls int64
		for _, bucket := range buckets {
			calls += bucket.SuccessCalls + bucket.FailureCalls
		}
		if err != nil || calls != want {
			t.Fatalf("buckets = %+v, %v; want %d", buckets, err, want)
		}
		window := AccountWindowUsageQuery{FromMS: from, ToMS: until + 1, HistoryScope: &scope}
		stats, err := repo.AccountWindowModelStats(ctx, []AccountWindowUsageQuery{window, window})
		calls = 0
		for _, stat := range stats {
			calls += stat.Calls
		}
		if err != nil || calls != want {
			t.Fatalf("window = %+v, %v; want %d", stats, err, want)
		}
		headers, err := repo.LatestHeaderSnapshotsForScopes(ctx, from+1, CredentialScopeFilter{scope})
		if err != nil || (want == 0 && len(headers) != 0) || (want > 0 && (len(headers) != 1 || headers[0].HeaderTraceID != "exact-end")) {
			t.Fatalf("headers = %+v, %v; active=%v", headers, err, want > 0)
		}
	}
	check(2) // Batched recent-requests path, without startup indexes.
	if err := sqliterepo.RunDerivedStartupMaintenance(ctx, db); err != nil {
		t.Fatal(err)
	}
	check(2) // Indexed recent-requests path agrees.
	exec(`update upgrade_credential_history_links set provenance_kind='history_manual'`)
	check(2)
	exec(`update upgrade_credential_autolink_runs set usage_revision = usage_revision + 1 where file = ?`, file)
	check(0) // Reuse the old scope and its old revision fence in every query.
	exec(`update upgrade_credential_autolink_candidates set evidence=json_set(evidence,'$.UsageRevision',8)`)
	check(2)
	exec(`update upgrade_credential_history_links set status='revoked'`)
	check(0)
}
