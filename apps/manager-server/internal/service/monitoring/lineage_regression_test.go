package monitoring

import (
	"context"
	"math"
	"testing"
	"time"

	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestMonitoringLineageBoundedLifetimeAfterArchive(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	base := time.Now().UnixMilli() - 60_000
	c := lineageFixtureCredential{"claude", "old.json", "old", "new.json", "new", "", ""}
	seedMonitoringLink(t, db, c.link(base+10, base+20))
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{"lineage-model": {Prompt: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertEvents(ctx, []usage.Event{
		c.event("archived-in-era", base+12, true), c.event("retained-in-era", base+17, true),
		c.event("reused-key", base+25, true), c.event("canonical-head", base+30, false),
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	req := AccountHistoryRequest{Accounts: []AccountHistoryTarget{c.history()}, CatchUp: true}
	if _, err := svc.AccountHistory(ctx, req); err != nil {
		t.Fatal(err)
	}
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	archiveMonitoringEventsThrough(t, ctx, db, base+15)
	req.CatchUp = false
	result, err := svc.AccountHistory(ctx, req)
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("history = %+v, %v", result, err)
	}
	item := result.Items[0]
	if item.SyncStatus != "partial" || item.TotalRequests != 2 || item.TotalTokens != 200 || item.TotalCost == nil || math.Abs(*item.TotalCost-0.0004) > 1e-9 || len(item.RecentRequests) != 2 {
		t.Fatalf("bounded history with archive = %+v", item)
	}
}

func TestMonitoringLineageCompleteBoundedLifetimeAfterArchive(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	base := time.Now().UnixMilli() - 60_000
	archived := lineageFixtureCredential{"claude", "archived-old.json", "old", "archived-new.json", "new", "", ""}
	unused := lineageFixtureCredential{"claude", "unused-old.json", "unused", "active.json", "active", "", ""}
	for _, c := range []lineageFixtureCredential{archived, unused} {
		seedMonitoringLink(t, db, c.link(base+10, base+20))
	}
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{"lineage-model": {Prompt: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertEvents(ctx, []usage.Event{
		archived.event("archived-in-era-1", base+12, true), archived.event("archived-in-era-2", base+14, true),
		unused.event("active-head", base+30, false),
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	req := AccountHistoryRequest{Accounts: []AccountHistoryTarget{archived.history(), unused.history()}, CatchUp: true}
	if _, err := svc.AccountHistory(ctx, req); err != nil {
		t.Fatal(err)
	}
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	archiveMonitoringEventsThrough(t, ctx, db, base+15)
	coverage, err := db.UsageArchives.RawCoverage(ctx, base+10, base+21)
	if err != nil || coverage.RawDeletedEventCount != 2 || coverage.Incomplete {
		t.Fatalf("fixture must have two deleted in-era events: %+v, %v", coverage, err)
	}
	req.CatchUp = false
	result, err := svc.AccountHistory(ctx, req)
	if err != nil || len(result.Items) != 2 {
		t.Fatalf("history = %+v, %v", result, err)
	}
	for i, want := range []struct{ requests, firstSeen int64 }{{2, base + 12}, {1, base + 30}} {
		item := result.Items[i]
		if item.SyncStatus != "ready" || item.TotalRequests != want.requests || item.TotalTokens != want.requests*100 ||
			item.TotalCost == nil || math.Abs(*item.TotalCost-float64(want.requests)*0.0002) > 1e-9 ||
			item.FirstSeenMS == nil || *item.FirstSeenMS != want.firstSeen {
			t.Fatalf("history item %d = %+v", i, item)
		}
	}
}

func TestMonitoringLineageSharedFilenameRejectsBlankIndex(t *testing.T) {
	for _, oldFile := range []string{"same.json", "Same.json"} {
		t.Run(oldFile, func(t *testing.T) {
			db := newMonitoringTestStore(t)
			ctx := context.Background()
			base := time.Now().UnixMilli() - 1000
			c := lineageFixtureCredential{"claude", oldFile, "old-idx", "same.json", "new-idx", "", ""}
			blank := c.event("blank-index", base+15, false)
			blank.AuthIndex = ""
			if _, err := db.InsertEvents(ctx, []usage.Event{blank}); err != nil {
				t.Fatal(err)
			}
			svc := New(db)
			req := AccountHistoryRequest{Accounts: []AccountHistoryTarget{c.history()}, CatchUp: true}
			check := func(wantCalls int64, wantTimes ...int64) {
				t.Helper()
				result, err := svc.AccountHistory(ctx, req)
				if err != nil || len(result.Items) != 1 {
					t.Fatalf("history = %+v, %v", result, err)
				}
				item := result.Items[0]
				var calls int64
				for _, bucket := range item.RecentBuckets {
					calls += bucket.Success + bucket.Failed
				}
				if calls != wantCalls || len(item.RecentRequests) != len(wantTimes) {
					t.Fatalf("want %d bucket calls and %d recent requests; got %d calls, rows %+v", wantCalls, len(wantTimes), calls, item.RecentRequests)
				}
				for i, ts := range wantTimes {
					if item.RecentRequests[i].TimestampMS != ts {
						t.Fatalf("unexpected recent request: %+v, want timestamp %d", item.RecentRequests[i], ts)
					}
				}
			}
			check(1) // Single-era canonical buckets still accept a blank index.
			seedMonitoringLink(t, db, c.link(base+10, base+20))
			check(0)
			if _, err := db.InsertEvents(ctx, []usage.Event{c.event("old-attributed", base+16, true), c.event("new-attributed", base+30, false)}); err != nil {
				t.Fatal(err)
			}
			check(2, base+30, base+16)
		})
	}
}

func TestMonitoringLineageRejectedAliasForkKeepsBlankIndexExcludedFromBuckets(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	base := time.Now().UnixMilli() - 1000
	headA := lineageFixtureCredential{"vertex", "same.json", "old-idx", "same.json", "head-a", "", ""}
	headB := lineageFixtureCredential{"vertex-compat", "same.json", "old-idx", "same.json", "head-b", "", ""}
	seedMonitoringLink(t, db, headA.link(base+10, base+20))
	seedMonitoringLink(t, db, headB.link(base+10, base+20))

	blank := headA.event("blank-index", base+15, false)
	blank.AuthIndex = ""
	headAEvent := headA.event("head-a-attributed", base+30, false)
	if _, err := db.InsertEvents(ctx, []usage.Event{blank, headAEvent}); err != nil {
		t.Fatal(err)
	}

	result, err := New(db).AccountHistory(ctx, AccountHistoryRequest{
		Accounts: []AccountHistoryTarget{headA.history()},
		CatchUp:  true,
	})
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("history = %+v, %v", result, err)
	}
	var bucketCalls int64
	for _, bucket := range result.Items[0].RecentBuckets {
		bucketCalls += bucket.Success + bucket.Failed
	}
	if bucketCalls != 1 || len(result.Items[0].RecentRequests) != 1 || result.Items[0].RecentRequests[0].TimestampMS != base+30 {
		t.Fatalf("forked ambiguous target admitted blank-index bucket call: calls=%d recent=%+v", bucketCalls, result.Items[0].RecentRequests)
	}
}

func TestMonitoringLineageHeadersRecoverInEraAndPreferLiveHead(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	base := now - 1000
	bounded := lineageFixtureCredential{"claude", "A.json", "a", "B.json", "b", "", ""}
	legacy := lineageFixtureCredential{"claude", "legacy.json", "legacy", "legacy-head.json", "legacy-head", "", ""}
	newer := lineageFixtureCredential{"claude", "skew-old.json", "skew-old", "skew-head.json", "skew-head", "", ""}
	equal := lineageFixtureCredential{"claude", "equal-old.json", "equal-old", "equal-head.json", "equal-head", "", ""}
	for _, c := range []lineageFixtureCredential{bounded, legacy} {
		seedMonitoringLink(t, db, c.link(base+80, base+100))
	}
	for _, c := range []lineageFixtureCredential{newer, equal} {
		seedMonitoringLink(t, db, c.link(0, 0))
	}
	upper := lineageFixtureCredential{provider: "claude", newFile: "Foo.json", newIndex: "same"}
	lower := lineageFixtureCredential{provider: "claude", newFile: "foo.json", newIndex: "same"}
	legacyIn := legacy.event("legacy-inside", base+90, true)
	legacyOut := legacy.event("legacy-outside", base+110, true)
	legacyIn.AuthFileSnapshot, legacyOut.AuthFileSnapshot = "", ""
	events := []usage.Event{
		bounded.event("inside", base+90, true), bounded.event("outside", base+110, true), legacyIn, legacyOut,
		newer.event("live-skew-head", base+85, false), newer.event("skewed-ancestor", base+120, true),
		equal.event("live-equal-head", base+95, false), equal.event("equal-ancestor-later-id", base+95, true),
		upper.event("uppercase", base+101, false), lower.event("lowercase", base+102, false),
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	check := func(t *testing.T) {
		result, err := svc.HeaderSnapshots(ctx, HeaderSnapshotsRequest{Days: 1, Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		byFile := map[string]HeaderSnapshot{}
		for _, item := range result.Items {
			byFile[item.AuthFileSnapshot] = item
		}
		if item := byFile[bounded.newFile]; item.TimestampMS != base+90 || item.HeaderTraceID != "inside" || byFile[bounded.oldFile].HeaderTraceID != "outside" {
			t.Fatalf("bounded projection chose the wrong observation: %+v", result.Items)
		}
		if item := byFile[legacy.newFile]; item.TimestampMS != base+90 || item.HeaderTraceID != "legacy-inside" {
			t.Fatalf("legacy source projection = %+v", item)
		}
		if byFile[newer.newFile].HeaderTraceID != "live-skew-head" || byFile[equal.newFile].HeaderTraceID != "live-equal-head" {
			t.Fatalf("ancestor beat a live head: %+v", result.Items)
		}
		if byFile[upper.newFile].HeaderTraceID != "uppercase" || byFile[lower.newFile].HeaderTraceID != "lowercase" {
			t.Fatalf("case-distinct snapshots collapsed: %+v", result.Items)
		}
	}
	t.Run("raw tail", check)
	catchUpLineageMonitoringRollups(t, ctx, db, now)
	t.Run("latest projection", check)
}

func TestMonitoringLineageHeadersDoNotCrossMemberLaneOntoWildcardFork(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	base := now - 1000

	preToMid := lineageFixtureCredential{"vertex", "Pre.json", "pre", "Mid.json", "mid", "", "m2"}.link(base+10, base+20)
	preToMid.MemberDiscriminator = "id:m2"
	midWildcard := lineageFixtureCredential{"vertex", "Mid.json", "mid", "C.json", "head-c", "", ""}.link(base+10, base+30)
	midWildcard.MemberDiscriminator = ""
	midMember1 := lineageFixtureCredential{"vertex-compat", "Mid.json", "mid", "D.json", "head-d", "", "m1"}.link(base+10, base+30)
	midMember1.MemberDiscriminator = "id:m1"
	seedMonitoringLink(t, db, preToMid)
	seedMonitoringLink(t, db, midWildcard)
	seedMonitoringLink(t, db, midMember1)

	preEvt := lineageFixtureCredential{"vertex", "Pre.json", "pre", "Mid.json", "mid", "", "m2"}.event("pre-header", base+15, true)
	preEvt.HeaderTraceID = "trace-pre-m2"
	if _, err := db.InsertEvents(ctx, []usage.Event{preEvt}); err != nil {
		t.Fatal(err)
	}

	svc := New(db)
	check := func(t *testing.T) {
		result, err := svc.HeaderSnapshots(ctx, HeaderSnapshotsRequest{Days: 1, Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		byFile := map[string]HeaderSnapshot{}
		for _, item := range result.Items {
			byFile[item.AuthFileSnapshot] = item
		}
		if item, ok := byFile["C.json"]; ok {
			t.Fatalf("header snapshot crossed member lane onto forked wildcard head C.json: %+v", item)
		}
		if item, ok := byFile["D.json"]; ok {
			t.Fatalf("header snapshot crossed member lane onto D.json: %+v", item)
		}
		if item, ok := byFile["Mid.json"]; !ok || item.AuthIndex != "mid" || item.HeaderTraceID != "trace-pre-m2" {
			t.Fatalf("expected header snapshot to stop at Mid.json, got %+v", result.Items)
		}
	}
	t.Run("raw tail", check)
	catchUpLineageMonitoringRollups(t, ctx, db, now)
	t.Run("latest projection", check)
}

func TestMonitoringLineageWindowsMergeDisjointMemberEras(t *testing.T) {
	db, sqlDB := openMonitoringTestStoreWithSQL(t)
	ctx := context.Background()
	base := time.Now().UnixMilli() - 1000
	ab := lineageFixtureCredential{"codex", "a.json", "a", "b.json", "b", "member@example.test", "12345678-1234-1234-1234-123456789abc"}
	bc := ab
	bc.oldFile, bc.oldIndex, bc.newFile, bc.newIndex = "b.json", "b", "c.json", "c"
	stored := seedMonitoringLink(t, db, ab.link(base+10, base+20))
	// A legacy project snapshot must not override the link's direct Workspace evidence.
	if _, err := sqlDB.ExecContext(ctx, `update upgrade_credential_lineage_links set project_id_snapshot = ? where lineage_key = ?`,
		"codex-account-id:v1:87654321-4321-4321-4321-cba987654321", stored.LineageKey); err != nil {
		t.Fatal(err)
	}
	seedMonitoringLink(t, db, bc.link(base+30, base+40))
	head := bc
	head.account, head.workspace = "", ""
	if _, err := db.InsertEvents(ctx, []usage.Event{
		ab.event("era-a", base+20, true), bc.event("era-gap", base+25, true),
		bc.event("era-b", base+30, true), head.event("era-c", base+50, false),
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	check := func(t *testing.T) {
		result, err := svc.AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: []AccountWindowUsageTarget{head.window("eras", base+1, base+60)}})
		if err != nil || len(result.Items) != 1 || result.Items[0].TotalRequests != 3 || result.Items[0].TotalTokens != 300 {
			t.Fatalf("disjoint account windows = %+v, %v", result, err)
		}
	}
	t.Run("raw", check)
	catchUpLineageMonitoringRollups(t, ctx, db, base+1000)
	t.Run("projected", check)
}

func TestMonitoringLineageCodexLegacyAncestorSharesMemberKey(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	base := time.Now().UnixMilli() - 1000
	c := lineageFixtureCredential{"codex", "old.json", "old", "new.json", "new", "member@example.test", "12345678-1234-1234-1234-123456789abc"}
	seedMonitoringLink(t, db, c.link(base+10, base+30))
	preEra := c.event("pre-era-file-index", base+5, true)
	legacy := c.event("legacy-file-index", base+15, true)
	preEra.AuthAccountIDSnapshot, legacy.AuthAccountIDSnapshot = "", ""
	if err := db.SaveModelPrices(ctx, map[string]store.ModelPrice{"lineage-model": {Prompt: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertEvents(ctx, []usage.Event{
		preEra, legacy, c.event("member-anchor", base+20, true), c.event("current-member", base+40, false),
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	history, err := svc.AccountHistory(ctx, AccountHistoryRequest{Accounts: []AccountHistoryTarget{c.history()}, CatchUp: true})
	if err != nil || len(history.Items) != 1 || history.Items[0].TotalRequests != 3 || history.Items[0].TotalTokens != 300 ||
		history.Items[0].TotalCost == nil || math.Abs(*history.Items[0].TotalCost-0.0006) > 1e-9 {
		t.Fatalf("member and bounded legacy lifetime totals = %+v, %v", history, err)
	}
	check := func(t *testing.T) {
		result, err := svc.AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: []AccountWindowUsageTarget{c.window("legacy", base+1, base+50)}})
		if err != nil || len(result.Items) != 1 || result.Items[0].TotalRequests != 3 || result.Items[0].TotalTokens != 300 {
			t.Fatalf("member and bounded legacy window totals = %+v, %v", result, err)
		}
	}
	t.Run("raw", check)
	catchUpLineageMonitoringRollups(t, ctx, db, base+1000)
	t.Run("projected", check)
}

func TestMonitoringLineageAnalyticsUnionsSelectedMiddleAndTerminalEras(t *testing.T) {
	db := newMonitoringTestStore(t)
	ctx := context.Background()
	base := time.Now().UnixMilli() - 1000
	ab := lineageFixtureCredential{"claude", "a.json", "a", "b.json", "b", "", ""}
	bc := lineageFixtureCredential{"claude", "b.json", "b", "c.json", "c", "", ""}
	seedMonitoringLink(t, db, ab.link(base+10, base+20))
	seedMonitoringLink(t, db, bc.link(base+30, base+40))
	events := []usage.Event{ab.event("a-in", base+15, true), bc.event("b-in", base+35, true), bc.event("c-live", base+45, false), ab.event("a-after-cutoff", base+25, true)}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	result, err := svc.Analytics(ctx, Request{FromMS: base, ToMS: base + 60,
		Filters: Filters{AuthFiles: []string{ab.newFile, bc.newFile}, AuthIndices: []string{ab.newIndex, bc.newIndex}},
		Include: Include{Summary: true, SummaryProfile: "compact", EventsPage: &EventsPage{Limit: 10}}})
	if err != nil || result.Summary.TotalCalls != 3 || len(result.Events.Items) != 3 {
		t.Fatalf("multi-era union = %+v, %v", result, err)
	}
	for i, item := range result.Events.Items {
		if item.EventHash != events[2-i].EventHash {
			t.Fatalf("unexpected event in union: %+v", item)
		}
	}
}

func TestMonitoringProviderAliasesAcrossRawAndDerivedReads(t *testing.T) {
	db, sqlDB := openMonitoringTestStoreWithSQL(t)
	ctx := context.Background()
	day := int64(24 * 60 * 60 * 1000)
	from := time.Now().UnixMilli()/day*day - day
	to := from + day
	xai := lineageFixtureCredential{"xai", "x-old.json", "x-old", "x-new.json", "x-new", "", ""}
	gemini := lineageFixtureCredential{"gemini-cli", "g-old.json", "g-old", "g-new.json", "g-new", "", ""}
	interactions := lineageFixtureCredential{"gemini-interactions", "i-old.json", "i-old", "i-new.json", "i-new", "", ""}
	vertex := lineageFixtureCredential{"vertex-compat", "v-old.json", "v-old", "v-new.json", "v-new", "", ""}
	type fixture struct {
		credential lineageFixtureCredential
		spellings  []string
	}
	cases := []fixture{
		{xai, []string{"xai", "grok", "x-ai", "x_ai"}},
		{gemini, []string{"gemini-cli", "gemini_cli"}},
		{interactions, []string{"gemini-interactions", "gemini_interactions", "interactions"}},
		{vertex, []string{"vertex-compat", "vertex_compat", "vertex"}},
	}
	var events []usage.Event
	for _, tc := range cases {
		for i, provider := range tc.spellings {
			event := tc.credential.event(provider, from+int64(15+i), i != 0)
			event.Provider, event.AuthProviderSnapshot = provider, provider
			if i%2 == 1 {
				event.AuthProviderSnapshot = ""
			}
			events = append(events, event)
		}
	}
	if _, err := db.InsertEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	checkAnalytics := func(t *testing.T, tc fixture, filters Filters, search string, want int64) {
		t.Helper()
		result, err := svc.Analytics(ctx, Request{FromMS: from, ToMS: to, SearchQuery: search, Filters: filters,
			Include: Include{Summary: true, SummaryProfile: "compact", AccountStats: true, EventsPage: &EventsPage{Limit: 10}}})
		if err != nil || result.Summary.TotalCalls != want || int64(len(result.Events.Items)) != want {
			t.Fatalf("%s analytics calls want %d: %+v, %v", tc.credential.provider, want, result, err)
		}
	}
	for _, tc := range cases {
		checkAnalytics(t, tc, Filters{Providers: []string{tc.credential.provider}}, "%", int64(len(tc.spellings)))
	}
	catchUpLineageMonitoringRollups(t, ctx, db, to)
	catchUpMonitoringCube(t, ctx, db, to)
	for _, tc := range cases {
		want := int64(len(tc.spellings))
		for _, provider := range []string{tc.credential.provider, tc.spellings[len(tc.spellings)-1]} {
			filter := store.AnalyticsFilter{FromMS: from, ToMS: to, Providers: []string{provider}, IncludeFailed: true}
			rows, _, available, err := db.UsageMonitoringAccountStats(ctx, filter)
			var dailyCalls int64
			for _, row := range rows {
				dailyCalls += row.Calls
			}
			if err != nil || !available || dailyCalls != want {
				t.Fatalf("%s daily calls = %d, ready=%v, err=%v", provider, dailyCalls, available, err)
			}
			tx, err := sqlDB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, source := range []string{"raw", "cube"} {
				buckets, gotSource, err := usageeventrepo.QueryTelemetryDimensionBucketsTx(ctx, tx, filter, usageeventrepo.TelemetryDimProvider, source == "cube")
				if err != nil || gotSource != source || len(buckets) != 1 || buckets[0].Calls != want {
					_ = tx.Rollback()
					t.Fatalf("%s telemetry buckets (%s) = %+v, source=%s, %v", provider, source, buckets, gotSource, err)
				}
			}
			_ = tx.Rollback()
			comparison := false
			cube, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{FromMS: from, ToMS: to, Filters: Filters{Providers: []string{provider}}, IncludeComparison: &comparison})
			if err != nil || cube.Source != cubeSourceCube {
				t.Fatalf("%s cube did not use derived results: %+v, %v", provider, cube, err)
			}
			var cubeCalls int64
			for _, row := range cube.Rows {
				cubeCalls += row[6].(int64)
			}
			if cubeCalls != want {
				t.Fatalf("%s cube calls = %d, want %d", provider, cubeCalls, want)
			}
		}
		c := tc.credential
		filters := Filters{Providers: []string{c.provider}, AuthFiles: []string{c.newFile}, AuthIndices: []string{c.newIndex}}
		checkAnalytics(t, tc, filters, "", 1)
		filters.Providers = []string{tc.spellings[len(tc.spellings)-1]}
		checkAnalytics(t, tc, filters, "%", 1)
		seedMonitoringLink(t, db, c.link(from+10, from+40))
		checkAnalytics(t, tc, filters, "", want)
		filters.Providers = []string{c.provider}
		checkAnalytics(t, tc, filters, "%", want)
	}
}
