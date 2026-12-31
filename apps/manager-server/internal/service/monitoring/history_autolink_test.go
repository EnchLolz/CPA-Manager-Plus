package monitoring

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	lineage "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
	usageservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func newHistoryAutolinkFixture(t *testing.T, cut int64) (*store.Store, lineageFixtureCredential) {
	t.Helper()
	db, sqlDB := openMonitoringTestStoreWithSQL(t)
	c := lineageFixtureCredential{"antigravity", "sample.json", "abcd000000000001", "sample.json", "abcd000000000002", "test@example.org", ""}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := sqlDB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`insert into upgrade_operations(id,stage,domains_done,source_kind,source_version,source_fingerprint_before,source_fingerprint_after,backup_manifest_sha256,created_at_ms,updated_at_ms) values(1,'complete','["source_copy"]','upgraded-legacy','v1.14.14','before','after','manifest',?,?)`, cut, cut+50)
	exec(`update upgrade_operations set domains_done='["source_copy","cpa_config"]',verification='{"targetMode":"managed","sourceFingerprint":"after","domains":["source_copy","cpa_config"],"observedAtMs":1750000000020}' where id=1`)
	exec(`insert into gateway_credential_identities(id,revision,lifecycle,created_at_ms,updated_at_ms) values('credential',1,'active',?,?)`, cut, cut)
	exec(`insert into gateway_credential_source_bindings(credential_id,runtime_identity,source_auth_id,auth_index,provider,physical_name,account_snapshot,first_seen_at_ms,last_seen_at_ms) values('credential','managed',?,?,'antigravity',?,?,?,?)`, c.newFile, c.newIndex, c.newFile, c.account, cut+1, cut+1)
	return db, c
}

func scanHistoryAutolink(t *testing.T, ctx context.Context, s *lineage.Service) {
	t.Helper()
	for range 8 {
		more, err := s.HistoryStep(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			return
		}
	}
	t.Fatal("scan did not settle")
}

func TestHistoryAutolinkMergedCountsRevokeAndRescan(t *testing.T) {
	ctx := context.Background()
	cut := time.Now().UnixMilli() - 30000
	db, c := newHistoryAutolinkFixture(t, cut)
	events := []usage.Event{c.event("before1", cut-200, true), c.event("before2", cut-100, true), c.event("after", cut+200, false)}
	for i := range events {
		events[i].AuthType = "oauth"
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	monitor := New(db)
	assertCalls := func(want int64) {
		t.Helper()
		out, err := monitor.AccountHistory(ctx, AccountHistoryRequest{Accounts: []AccountHistoryTarget{c.history()}, CatchUp: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Items) != 1 || out.Items[0].TotalRequests != want || out.Items[0].TotalTokens != 100*want {
			t.Fatalf("wrong history: %+v; want %d calls", out.Items, want)
		}
	}
	assertCalls(1)
	s := lineage.New(db.CredentialLineage, nil)
	decide := func(want, action string) {
		t.Helper()
		status, err := s.HistoryStatus(ctx)
		if err != nil || len(status.Items) != 1 || status.Items[0].State != want {
			t.Fatalf("%+v: %v", status, err)
		}
		item := status.Items[0]
		if err := s.HistoryAction(ctx, action, item.ID, item.Revision); err != nil {
			t.Fatal(err)
		}
	}
	scanHistoryAutolink(t, ctx, s)
	assertCalls(3)
	decide("auto_linked", "revoke")
	assertCalls(1)
	if err := s.HistoryAction(ctx, "rescan", "", 0); err != nil {
		t.Fatal(err)
	}
	scanHistoryAutolink(t, ctx, s)
	assertCalls(1)
	decide("revoked", "confirm")
	assertCalls(3)
	var raw, explicit int
	if err := db.SQLDB().QueryRow(`select count(*),(select count(*) from upgrade_credential_lineage_links) from usage_events`).Scan(&raw, &explicit); err != nil || raw != 3 || explicit != 0 {
		t.Fatalf("raw=%d explicit=%d err=%v", raw, explicit, err)
	}
}

func TestAccountWindowUsageProjectedHistoryScopeSparseArchive(t *testing.T) {
	ctx := context.Background()
	d0 := time.Date(2025, time.August, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	day := 24 * time.Hour.Milliseconds()
	d1, d2, d3, d4 := d0+day, d0+2*day, d0+3*day, d0+4*day
	cut := d4 + 500
	db, c := newHistoryAutolinkFixture(t, cut)
	other := lineageFixtureCredential{"claude", "other.json", "other", "other.json", "other", "", ""}

	// Freeze the archive before backfilling the account whose history we query.
	if _, err := db.InsertEvents(ctx, []usage.Event{
		other.event("first", d0+1000, false), other.event("before-history", d1+200, false),
		other.event("inside-history", d2+500, false), other.event("last", d4+200, false),
	}); err != nil {
		t.Fatal(err)
	}
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	archive := usageservice.New(db, usageservice.WithArchive(usageservice.ArchiveConfig{
		Directory: filepath.Join(t.TempDir(), "archives"), AggregateReadsEnabled: true,
	}))
	created, err := archive.CreateArchive(ctx, d4+300)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archive.ResumeArchive(ctx, created.Run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.VerifyArchive(ctx, created.Run.ID); err != nil {
		t.Fatal(err)
	}

	events := []usage.Event{c.event("old-1", d1+1000, true), c.event("old-3", d3+1000, true), c.event("head", cut+200, false)}
	for i := range events {
		events[i].AuthType = "oauth"
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	scanHistoryAutolink(t, ctx, lineage.New(db.CredentialLineage, func() time.Time { return time.UnixMilli(d4 + day) }))
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	if _, err := archive.DeleteArchive(ctx, created.Run.ID); err != nil {
		t.Fatal(err)
	}

	// The first deletion in [d1, d2) precedes the raw history slice. Only
	// the second day's deletion overlaps raw history, even across accounts.
	windows := []AccountWindowUsageTarget{
		c.window("clipped-clean", d1, d2),
		c.window("history-empty", d1+2000, d2),
		c.window("history-deleted", d2, d2+1000),
		c.window("history-clean-tail", d2+1000, d3+2000),
		c.window("post-era-projected", d4, d4+1000),
	}
	res, err := New(db).AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: windows})
	if err != nil || len(res.Items) != len(windows) {
		t.Fatalf("history windows = %+v, err = %v", res, err)
	}
	wantRequests := []int64{1, 0, 0, 1, 1}
	for i, item := range res.Items {
		wantIncomplete := windows[i].WindowKey == "history-deleted"
		if item.WindowKey != windows[i].WindowKey || item.CoverageIncomplete != wantIncomplete || item.TotalRequests != wantRequests[i] || item.TotalTokens != 100*wantRequests[i] {
			t.Errorf("%s: got %+v, want incomplete=%v requests=%d", windows[i].WindowKey, item, wantIncomplete, wantRequests[i])
		}
	}
}

func TestHistoryEvidencePricingRollupFastPathAndSafetyFallbacks(t *testing.T) {
	ctx := context.Background()
	cut := time.Now().UnixMilli() - 30_000
	db, c := newHistoryAutolinkFixture(t, cut)

	events := []usage.Event{
		c.event("old-1", cut-2000, true),
		c.event("old-2", cut-1000, true),
		c.event("new-1", cut+200, false),
	}
	for i := range events {
		events[i].AuthType = "oauth"
	}
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{
		events[0].Model: {Prompt: 2.0, Completion: 8.0},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	svc := lineage.New(db.CredentialLineage, nil)
	scanHistoryAutolink(t, ctx, svc)

	mon := New(db)
	query := AccountHistoryRequest{
		Accounts: []AccountHistoryTarget{{
			RowKey:               c.newFile,
			AuthFileSnapshot:     c.newFile,
			AuthProviderSnapshot: c.provider,
			AuthIndex:            c.newIndex,
			AccountSnapshot:      c.account,
		}},
	}

	// Fast-path active: rollup totals must match raw history fold (3 calls, 300 tokens).
	res, err := mon.AccountHistory(ctx, query)
	if err != nil || len(res.Items) != 1 || res.Items[0].TotalRequests != 3 || res.Items[0].TotalTokens != 300 {
		t.Fatalf("fast-path active = %+v, err = %v", res, err)
	}
	if res.Items[0].TotalCost == nil || *res.Items[0].TotalCost <= 0 {
		t.Fatalf("expected positive pricing cost on fast-path, got %v", res.Items[0].TotalCost)
	}

	// Verify raw fallback equivalence when monitoring projection is not caught up.
	if _, err := db.SQLDB().ExecContext(ctx, `update usage_monitoring_rollup_state set coverage_event_id = 0`); err != nil {
		t.Fatal(err)
	}
	resFallback, err := mon.AccountHistory(ctx, query)
	if err != nil || len(resFallback.Items) != 1 {
		t.Fatalf("fallback = %+v, err = %v", resFallback, err)
	}
	if resFallback.Items[0].TotalRequests != res.Items[0].TotalRequests ||
		resFallback.Items[0].TotalTokens != res.Items[0].TotalTokens ||
		resFallback.Items[0].TotalCost == nil || *resFallback.Items[0].TotalCost != *res.Items[0].TotalCost {
		t.Fatalf("fast-path vs raw fallback mismatch: fast=%+v fallback=%+v", res.Items[0], resFallback.Items[0])
	}

	// Restore monitoring projection, then insert an extra old-era event to bump usage_revision:
	// the fast-path fence must immediately drop the stale link back to 1 call.
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	extra := c.event("old-late", cut-500, true)
	extra.AuthType = "oauth"
	if _, err := db.InsertEvents(ctx, []usage.Event{extra}); err != nil {
		t.Fatal(err)
	}
	resStale, err := mon.AccountHistory(ctx, query)
	if err != nil || len(resStale.Items) != 1 || resStale.Items[0].TotalRequests != 1 {
		t.Fatalf("stale usage_revision should fence history link to 1 call, got %+v, err = %v", resStale, err)
	}
}

func TestHistoryEvidenceRollupRejectsMismatchedSetWithEqualAggregates(t *testing.T) {
	ctx := context.Background()
	cut := time.Now().UnixMilli() - 30_000
	db, c := newHistoryAutolinkFixture(t, cut)

	// Adversarial counterexample:
	// - 2 exact lowercase vertex endpoint events (success, 100 tokens each)
	// - 1 exact-provider padded uppercase middle event (" ABCD... ", success, 100 tokens)
	// - 1 unrelated-provider lowercase middle event (failed, 100 tokens)
	// Both the rollup set R (2 exact + 1 foreign-provider) and the history set H
	// (2 exact + 1 padded uppercase) have calls=3, tokens=300, identical min/max ts,
	// yet different failure counts! Exact set-equality proof MUST reject R and fall back
	// to raw so FailureCalls == 0 (not 1).
	e1 := c.event("old-start", cut-3000, true)
	e2 := c.event("old-end", cut-1000, true)
	paddedUpper := c.event("old-padded-upper", cut-2000, true)
	paddedUpper.AuthIndex = " " + strings.ToUpper(c.oldIndex) + " "
	foreignProvider := c.event("old-foreign-provider", cut-2000, true)
	foreignProvider.AuthProviderSnapshot = "vertex-compat"
	foreignProvider.Provider = "vertex-compat"
	foreignProvider.Failed = true
	newEv := c.event("new-1", cut+200, false)

	events := []usage.Event{e1, paddedUpper, foreignProvider, e2, newEv}
	for i := range events {
		events[i].AuthType = "oauth"
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	svc := lineage.New(db.CredentialLineage, nil)
	scanHistoryAutolink(t, ctx, svc)

	mon := New(db)
	res, err := mon.AccountHistory(ctx, AccountHistoryRequest{
		Accounts: []AccountHistoryTarget{{
			RowKey:               c.newFile,
			AuthFileSnapshot:     c.newFile,
			AuthProviderSnapshot: c.provider,
			AuthIndex:            c.newIndex,
			AccountSnapshot:      c.account,
		}},
	})
	if err != nil || len(res.Items) != 1 {
		t.Fatalf("account history = %+v, err = %v", res, err)
	}
	if res.Items[0].TotalRequests != 4 || res.Items[0].FailureCalls != 0 {
		t.Fatalf("expected 4 successful requests (no foreign-provider failure leakage), got %+v", res.Items[0])
	}
}
