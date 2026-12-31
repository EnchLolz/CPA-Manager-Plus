package monitoring

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	lineage "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

type lineageFixtureCredential struct {
	provider, oldFile, oldIndex, newFile, newIndex, account, workspace string
}

func (c lineageFixtureCredential) link(from, until int64) lineage.LineageLink {
	return lineage.LineageLink{
		Provider: c.provider, CredentialKind: lineage.CredentialKindOAuthFile,
		OldFileName: c.oldFile, OldAuthIndex: c.oldIndex, NewFileName: c.newFile, NewAuthIndex: c.newIndex,
		AccountSnapshot: c.account, AccountIDSnapshot: c.workspace,
		ValidFromMS: from, ValidUntilMS: until, Status: lineage.LinkStatusActive,
		ProvenanceKind: lineage.ProvenanceOperatorConfirmed, CreatedAtMS: until + 1, UpdatedAtMS: until + 1,
	}
}

func (c lineageFixtureCredential) event(label string, ts int64, old bool) usage.Event {
	file, index := c.newFile, c.newIndex
	if old {
		file, index = c.oldFile, c.oldIndex
	}
	row := monitoringEvent(label, ts, "lineage-model", index, "", false, 100, 0, 0, 0, 100, nil)
	row.AuthFileSnapshot, row.Source = file, file
	row.AuthProviderSnapshot, row.Provider = c.provider, c.provider
	row.AccountSnapshot, row.AuthAccountIDSnapshot = c.account, c.workspace
	row.HeaderTraceID, row.ClientCategory = label, "codex-cli"
	return row
}

func (c lineageFixtureCredential) history() AccountHistoryTarget {
	return AccountHistoryTarget{RowKey: c.newFile + "/" + c.newIndex, AuthFileSnapshot: c.newFile, AuthIndex: c.newIndex,
		AuthProviderSnapshot: c.provider, AccountSnapshot: c.account, AuthAccountIDSnapshot: c.workspace}
}

func (c lineageFixtureCredential) window(id string, from, to int64) AccountWindowUsageTarget {
	return AccountWindowUsageTarget{RowKey: c.newFile + "/" + c.newIndex, WindowKey: id, FromMS: from, ToMS: to,
		AuthFileSnapshot: c.newFile, AuthIndex: c.newIndex, AuthProviderSnapshot: c.provider,
		AccountSnapshot: c.account, AuthAccountIDSnapshot: c.workspace}
}

func seedMonitoringLink(t *testing.T, db *store.Store, link lineage.LineageLink) lineage.LineageLink {
	t.Helper()
	stored, _, err := db.CredentialLineage.UpsertLink(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func catchUpLineageMonitoringRollups(t *testing.T, ctx context.Context, db *store.Store, nowMS int64) {
	t.Helper()
	for _, catchUp := range []func(context.Context, int, int64) (store.UsageMonitoringCatchUpResult, error){
		db.CatchUpUsageMonitoringProjection, db.CatchUpUsageMonitoringMetadata, db.CatchUpUsageMonitoringStats,
	} {
		for {
			result, err := catchUp(ctx, 100, nowMS)
			if err != nil {
				t.Fatal(err)
			}
			if !result.Pending {
				break
			}
		}
	}
}

func TestMonitoringLineageUpgradeHistoryWindowsAndHeaders(t *testing.T) {
	db, sqlDB := openMonitoringTestStoreWithSQL(t)
	ctx := context.Background()
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{"lineage-model": {Prompt: 2}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	cut := now - 60_000
	ago := cut - 30_000
	antigravity := lineageFixtureCredential{"antigravity", "g-old.json", "g-old", "g-new.json", "g-new", "g@example.test", ""}
	claude := lineageFixtureCredential{"claude", "c-old.json", "c-old", "c-new.json", "c-new", "c@example.test", ""}
	member := lineageFixtureCredential{"codex", "m-old.json", "m-old", "m-new.json", "m-new", "member@example.test", "12345678-1234-1234-1234-123456789abc"}
	fallback := lineageFixtureCredential{"codex", "f-old.json", "f-old", "f-new.json", "f-new", "", ""}
	revoked := lineageFixtureCredential{"claude", "r-old.json", "r-old", "r-new.json", "r-new", "r@example.test", ""}
	outside := lineageFixtureCredential{"antigravity", "o-old.json", "o-old", "o-new.json", "o-new", "o@example.test", ""}
	credentials := []lineageFixtureCredential{antigravity, claude, member, fallback, revoked, outside}
	for _, c := range credentials {
		link := seedMonitoringLink(t, db, c.link(ago, cut))
		if c == revoked {
			if _, err := db.CredentialLineage.RevokeLink(ctx, link.LineageKey, "operator", now); err != nil {
				t.Fatal(err)
			}
		}
	}
	events := []usage.Event{
		antigravity.event("antigravity-old-outside-range", ago-1, true),
		antigravity.event("antigravity-old-at-cut", cut, true),
		antigravity.event("antigravity-head", cut+1, false),
		claude.event("claude-old-only", cut, true),
		member.event("codex-member-old", cut, true), member.event("codex-member-new", cut+1, false),
		fallback.event("codex-fallback-old", cut, true), fallback.event("codex-fallback-new", cut+1, false),
		revoked.event("revoked-old", cut, true), revoked.event("revoked-new", cut+1, false),
		outside.event("after-cutover", cut+2, true),
		outside.event("inside-cutover", cut-1, true),
	}
	// Keep the post-cutoff header as a separate assertion; this row only
	// contributes to the in-era lifetime and request counts.
	events[len(events)-1].HeaderTraceID = ""
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	var accounts []AccountHistoryTarget
	for _, c := range credentials {
		accounts = append(accounts, c.history())
	}
	history, err := svc.AccountHistory(ctx, AccountHistoryRequest{Accounts: accounts, CatchUp: true})
	if err != nil {
		t.Fatal(err)
	}
	wantLifetime := []int64{2, 1, 2, 2, 1, 1}
	wantRecent := []int64{2, 1, 2, 2, 1, 1}
	for i, item := range history.Items {
		canonical, _ := accountHistoryTargetKey(accounts[i])
		if item.RowKey != accounts[i].RowKey || item.AccountKey != canonical || item.TotalRequests != wantLifetime[i] || item.TotalTokens != wantLifetime[i]*100 || item.TotalCost == nil || math.Abs(*item.TotalCost-float64(wantLifetime[i])*0.0002) > 1e-9 {
			t.Fatalf("history %d = %+v", i, item)
		}
		var bucketCalls int64
		for _, bucket := range item.RecentBuckets {
			bucketCalls += bucket.Success + bucket.Failed
		}
		if int64(len(item.RecentRequests)) != wantRecent[i] || bucketCalls != wantRecent[i] {
			t.Fatalf("history %d recent = %+v (bucket calls %d)", i, item.RecentRequests, bucketCalls)
		}
	}
	if item := history.Items[5]; item.LastSeenMS == nil || *item.LastSeenMS != cut-1 || item.RecentRequests[0].TimestampMS != cut-1 {
		t.Fatalf("post-cutoff event entered lifetime totals or recent requests: %+v", item)
	}
	if history.Items[0].LatestRequest.HeaderTraceID != "antigravity-head" {
		t.Fatalf("latest request = %+v", history.Items[0].LatestRequest)
	}

	windows := []AccountWindowUsageTarget{
		antigravity.window("partial", ago-10, cut+3), antigravity.window("full", ago, cut+1), antigravity.window("disjoint", cut+1, cut+3),
		member.window("member", ago, cut+3), fallback.window("fallback", ago, cut+3),
		revoked.window("revoked", ago, cut+3), outside.window("outside", ago, cut+3),
	}
	// Append across the target-batch boundary; ancestor branches are appended
	// after the canonical batch and must still merge into their logical rows.
	for i := range 101 {
		windows = append(windows, antigravity.window(fmt.Sprintf("batch-%d", i), ago, cut+3))
	}
	assertWindows := func(t *testing.T) {
		t.Helper()
		result, err := svc.AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: windows})
		if err != nil || len(result.Items) != len(windows) {
			t.Fatalf("window results: len=%d, %v", len(result.Items), err)
		}
		for i, item := range result.Items {
			want := int64(2)
			if i < 7 {
				want = []int64{2, 1, 1, 2, 2, 1, 1}[i]
			}
			if item.TotalRequests != want || item.TotalTokens != want*100 || math.Abs(item.TotalCost-float64(want)*0.0002) > 1e-9 {
				t.Fatalf("window %d want %d requests: %+v", i, want, item)
			}
		}
	}
	t.Run("raw window batches", assertWindows)
	catchUpLineageMonitoringRollups(t, ctx, db, now)
	t.Run("projected window batches", assertWindows)

	snapshots, err := svc.HeaderSnapshots(ctx, HeaderSnapshotsRequest{Days: 1, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	byFile := make(map[string]HeaderSnapshot)
	for _, row := range snapshots.Items {
		byFile[row.AuthFileSnapshot] = row
	}
	if h := byFile[claude.newFile]; h.AuthIndex != claude.newIndex || h.AuthProviderSnapshot != "claude" || h.EventHash != events[3].EventHash || h.HeaderTraceID != "claude-old-only" || h.TimestampMS != cut {
		t.Fatalf("projected head = %+v", h)
	}
	if h := byFile[antigravity.newFile]; h.HeaderTraceID != "antigravity-head" {
		t.Fatalf("newer head did not win: %+v", h)
	}
	for _, file := range []string{antigravity.oldFile, claude.oldFile, member.oldFile, fallback.oldFile, outside.newFile} {
		if _, found := byFile[file]; found {
			t.Fatalf("unexpected snapshot for %s: %+v", file, byFile[file])
		}
	}
	if byFile[outside.oldFile].HeaderTraceID != "after-cutover" || byFile[revoked.oldFile].HeaderTraceID != "revoked-old" {
		t.Fatalf("out-of-era or revoked observations were projected: %+v", byFile)
	}
	limited, err := svc.HeaderSnapshots(ctx, HeaderSnapshotsRequest{Days: 1, Limit: 5})
	if err != nil || !reflect.DeepEqual(limited.Items, snapshots.Items[:5]) {
		t.Fatalf("limited head page = %+v, %v", limited.Items, err)
	}

	if _, err := sqlDB.ExecContext(ctx, "drop table upgrade_credential_lineage_links"); err != nil {
		t.Fatal(err)
	}
	unbridged, err := svc.AccountHistory(ctx, AccountHistoryRequest{Accounts: accounts[:2]})
	if err != nil || len(unbridged.Items) != 2 || unbridged.Items[0].TotalRequests != 1 || unbridged.Items[1].Matched {
		t.Fatalf("pre-migration history = %+v, %v", unbridged, err)
	}
	legacyWindow, err := svc.AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: windows[:1]})
	if err != nil || len(legacyWindow.Items) != 1 || legacyWindow.Items[0].TotalRequests != 1 {
		t.Fatalf("pre-migration window = %+v, %v", legacyWindow, err)
	}
	legacyHeaders, err := svc.HeaderSnapshots(ctx, HeaderSnapshotsRequest{Days: 1, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range legacyHeaders.Items {
		if h.AuthFileSnapshot == claude.newFile {
			t.Fatalf("pre-migration header projected: %+v", h)
		}
	}
	legacyAnalytics, err := svc.Analytics(ctx, Request{FromMS: ago, ToMS: now, Filters: Filters{AuthFiles: []string{antigravity.newFile}, AuthIndices: []string{antigravity.newIndex}}, Include: Include{Summary: true, SummaryProfile: "compact"}})
	if err != nil || legacyAnalytics.LineageScopeAliases != nil || legacyAnalytics.Summary.TotalCalls != 1 {
		t.Fatalf("pre-migration analytics = %+v, %v", legacyAnalytics, err)
	}
}

func TestMonitoringLineageAnalyticsSelectsExactTuplesAcrossProjectionAndRawTail(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	from := time.Now().UTC().Truncate(24 * time.Hour).Add(-7 * 24 * time.Hour).UnixMilli()
	to := from + (7 * 24 * time.Hour).Milliseconds()
	cut := from + (3*24*time.Hour + 12*time.Hour + time.Second).Milliseconds()
	c := lineageFixtureCredential{"antigravity", "old.json", "old-index", "new.json", "new-index", "viewer@example.test", ""}
	seedMonitoringLink(t, db, c.link(from+10, cut))
	legacy := c.event("old-legacy-source", cut, true)
	legacy.AuthFileSnapshot, legacy.AuthIndex = "", " OLD-INDEX "
	cross := c.event("cross-product", cut-1, true)
	cross.AuthIndex = c.newIndex
	foreign := c.event("same-tuple-other-provider", cut, true)
	foreign.AuthProviderSnapshot, foreign.Provider = "claude", "claude"
	events := []usage.Event{
		c.event("pre-valid-from", from+9, true), c.event("on-valid-from", from+10, true),
		c.event("older-on-cut", cut, true), legacy, cross, foreign,
		c.event("reject-one-ms-after-cut", cut+1, true),
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	catchUpLineageMonitoringRollups(t, ctx, db, to)
	head := c.event("raw-head", cut+1, false)
	if _, err := db.InsertEvents(ctx, []usage.Event{head}); err != nil {
		t.Fatal(err)
	}
	// Keep the daily and projection state behind the newest event.
	svc := New(db, true)
	filters := Filters{AuthFiles: []string{c.newFile}, AuthIndices: []string{c.newIndex}}
	checkAnalytics := func(t *testing.T, search string, explicitAncestor bool) {
		t.Helper()
		req := Request{FromMS: from, ToMS: to, SearchQuery: search, Filters: filters, Include: Include{Summary: true, SummaryProfile: "compact", AccountStats: true, EventsPage: &EventsPage{Limit: 1}}}
		want := []string{head.EventHash, events[3].EventHash, events[2].EventHash, events[1].EventHash}
		if explicitAncestor {
			want = []string{head.EventHash, events[6].EventHash, events[3].EventHash, events[2].EventHash, events[1].EventHash, events[0].EventHash}
		}
		wantCalls := int64(len(want))
		var revision string
		for i, hash := range want {
			response, err := svc.Analytics(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if (i == 0 && (response.Summary == nil || response.Summary.TotalCalls != wantCalls)) || response.Events == nil || response.Events.TotalCount != wantCalls || len(response.Events.Items) != 1 || response.Events.Items[0].EventHash != hash || response.Events.HasMore != (i < len(want)-1) {
				t.Fatalf("page %d: summary=%+v events=%+v", i, response.Summary, response.Events)
			}
			var accountCalls int64
			for _, row := range response.AccountStats {
				accountCalls += row.Calls
			}
			if accountCalls != wantCalls {
				t.Fatalf("account stats calls = %d: %+v", accountCalls, response.AccountStats)
			}
			aliases := response.LineageScopeAliases
			if aliases == nil || !reflect.DeepEqual(aliases.AuthIndices, []string{"old-index"}) || !reflect.DeepEqual(aliases.AuthFiles, []string{"old.json"}) || len(aliases.Revision) != 16 {
				t.Fatalf("aliases = %+v", aliases)
			}
			if i == 0 {
				revision = aliases.Revision
			} else if aliases.Revision != revision {
				t.Fatalf("scope revision changed across pages: %q != %q", aliases.Revision, revision)
			}
			nextMS, nextID := response.Events.NextBeforeMS, response.Events.NextBeforeID
			req.Include.EventsPage = &EventsPage{Limit: 1, BeforeMS: &nextMS, BeforeID: &nextID}
			// Subsequent pages request count separately from summary.
			req.Include.Summary = false
		}
	}
	t.Run("inferred provider, projection and raw tail", func(t *testing.T) { checkAnalytics(t, "", false) })
	filters.Providers = []string{c.provider}
	t.Run("explicit provider, raw fallback", func(t *testing.T) { checkAnalytics(t, "%", false) })

	filters.AuthFiles = []string{c.newFile, c.oldFile}
	filters.AuthIndices = []string{c.newIndex, c.oldIndex}
	t.Run("explicit old and new selectors preserve direct ancestor without mixed tuples", func(t *testing.T) { checkAnalytics(t, "", true) })
	filters.AuthFiles, filters.AuthIndices = []string{c.newFile}, []string{c.newIndex}

	catchUpMonitoringCube(t, ctx, db, to)
	includeComparison := false
	plainCube, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{FromMS: from, ToMS: to, IncludeComparison: &includeComparison})
	if err != nil || plainCube.Source != cubeSourceCube {
		t.Fatalf("fixture must have a ready cube: %+v, %v", plainCube, err)
	}
	cube, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{FromMS: from, ToMS: to, Filters: filters, IncludeComparison: &includeComparison})
	if err != nil || cube.Source != cubeSourceRaw {
		t.Fatalf("lineage must read the raw cube source: %+v, %v", cube, err)
	}
	var cubeCalls int64
	for _, row := range cube.Rows {
		cubeCalls += row[6].(int64)
	}
	if cubeCalls != 4 {
		t.Fatalf("cube calls = %d; columns=%+v rows=%+v", cubeCalls, cube.Columns, cube.Rows)
	}
	telemetry, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{FromMS: from, ToMS: to, Filters: filters})
	if err != nil || telemetry.Summary.TotalCalls != 4 {
		t.Fatalf("telemetry = %+v, %v", telemetry, err)
	}
	clients, err := svc.AnalyticsClients(ctx, AnalyticsClientsRequest{FromMS: from, ToMS: to, Filters: filters})
	if err != nil || len(clients.Categories) != 1 || clients.Categories[0].Calls != 4 {
		t.Fatalf("clients = %+v, %v", clients, err)
	}

	otherProvider := c
	otherProvider.provider, otherProvider.oldFile, otherProvider.oldIndex = "claude", "different-old.json", "different-old"
	seedMonitoringLink(t, db, otherProvider.link(from+10, cut))
	filters.Providers = nil
	ambiguous, err := svc.Analytics(ctx, Request{FromMS: from, ToMS: to, Filters: filters, Include: Include{Summary: true, SummaryProfile: "compact"}})
	if err != nil || ambiguous.LineageScopeAliases != nil || ambiguous.Summary.TotalCalls != 1 {
		t.Fatalf("ambiguous provider widened the scope: %+v, %v", ambiguous, err)
	}
	encoded, err := json.Marshal(ambiguous)
	if err != nil || strings.Contains(string(encoded), "lineage_scope_aliases") {
		t.Fatalf("unexpected aliases in wire response: %s, %v", encoded, err)
	}
	filters.Providers = []string{c.provider}
	t.Run("explicit provider resolves ambiguity", func(t *testing.T) { checkAnalytics(t, "", false) })

	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	archiveMonitoringEventsThrough(t, ctx, db, cut+1)
	archived, err := svc.Analytics(ctx, Request{FromMS: from, ToMS: to, Filters: filters, Include: Include{Summary: true, SummaryProfile: "compact", EventsPage: &EventsPage{Limit: 10}}})
	if err != nil || archived.Summary.TotalCalls != 4 || archived.Events.TotalCount != 1 || len(archived.Events.Items) != 1 || archived.Events.Items[0].EventHash != head.EventHash {
		t.Fatalf("archived range: summary=%+v events=%+v coverage=%+v err=%v", archived.Summary, archived.Events, archived.Coverage, err)
	}
}

func TestMonitoringLineageAnalyticsRevisionTracksBoundsNotOrder(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	svc := New(db)
	a := lineageFixtureCredential{"claude", "a-old.json", "a-old", "a.json", "a", "", ""}
	b := lineageFixtureCredential{"claude", "b-old.json", "b-old", "b.json", "b", "", ""}
	stored := seedMonitoringLink(t, db, a.link(10, 20))
	seedMonitoringLink(t, db, b.link(30, 40))
	filter := store.AnalyticsFilter{
		Providers: []string{"claude"}, AuthFiles: []string{a.newFile, b.newFile}, AuthIndices: []string{a.newIndex, b.newIndex},
	}
	getAliases := func() LineageScopeAliases {
		t.Helper()
		_, aliases, err := svc.buildAnalyticsFilter(ctx, filter)
		if err != nil || aliases == nil || len(aliases.Revision) != 16 {
			t.Fatalf("scope aliases = %+v, %v", aliases, err)
		}
		return *aliases
	}
	before := getAliases()
	filter.AuthFiles = []string{b.newFile, a.newFile}
	filter.AuthIndices = []string{b.newIndex, a.newIndex}
	if got := getAliases(); !reflect.DeepEqual(got, before) {
		t.Fatalf("reordered filter changed scope aliases: %+v, want %+v", got, before)
	}
	updated := seedMonitoringLink(t, db, a.link(10, 21))
	if updated.LineageKey != stored.LineageKey {
		t.Fatalf("bounds-only update changed persisted lineage identity: %s != %s", updated.LineageKey, stored.LineageKey)
	}
	after := getAliases()
	if after.Revision == before.Revision || !reflect.DeepEqual(after.AuthIndices, before.AuthIndices) || !reflect.DeepEqual(after.AuthFiles, before.AuthFiles) {
		t.Fatalf("bounds-only update should change only the revision: before %+v, after %+v", before, after)
	}
}
