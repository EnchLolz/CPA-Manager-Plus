package monitoring

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	usageevent "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestAccountWindowCoverageIncompleteRanges(t *testing.T) {
	day := time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	windows := []AccountWindowUsageTarget{
		{FromMS: day - 100, ToMS: day},
		{FromMS: day, ToMS: day + 100},
		{FromMS: day + 200, ToMS: day + 300},
		{FromMS: day + 400, ToMS: day + 500},
		{FromMS: day + 24*time.Hour.Milliseconds(), ToMS: day + 24*time.Hour.Milliseconds() + 100},
	}
	coverage := store.UsageArchiveRawCoverage{RawDeletedEventCount: 2, MinDeletedTimestampMS: day + 100, MaxDeletedTimestampMS: day + 400}
	for _, tc := range []struct {
		name       string
		coverage   store.UsageArchiveRawCoverage
		probeErr   error
		projection bool
		want       []bool
	}{
		{"raw fallback sparse gap", coverage, nil, false, []bool{false, false, false, true, false}},
		{"projection restores archived data", coverage, nil, true, []bool{false, false, false, false, false}},
		{"interior probe error", coverage, errors.New("unavailable"), false, []bool{false, false, true, true, false}},
		{"marked day", store.UsageArchiveRawCoverage{IncompleteDays: []store.UsageArchiveCoverageIncompleteDay{{Day: "2026-08-10"}}}, nil, true, []bool{false, true, true, true, false}},
		{"invalid mark", store.UsageArchiveRawCoverage{IncompleteDays: []store.UsageArchiveCoverageIncompleteDay{{Day: "invalid"}}}, nil, true, []bool{true, true, true, true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := accountWindowCoverageIncomplete(windows, tc.coverage, tc.projection, nil, func(from, to int64) (bool, error) {
				if tc.projection || from != day+200 || to != day+300 {
					t.Fatalf("unexpected probe [%d, %d)", from, to)
				}
				return false, tc.probeErr
			})
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("window %d: got %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestProjectedWindowCoverageChecksOnlyRawHistorySlices(t *testing.T) {
	windows := make([]AccountWindowUsageTarget, 3)
	for i := range windows {
		windows[i] = AccountWindowUsageTarget{FromMS: 1, ToMS: 100}
	}
	coverage := store.UsageArchiveRawCoverage{RawDeletedEventCount: 1, MinDeletedTimestampMS: 30, MaxDeletedTimestampMS: 30}
	queries := []store.AccountWindowUsageQuery{
		{RequestIndex: 0, FromMS: 1, ToMS: 100},
		{RequestIndex: 1, FromMS: 1, ToMS: 30, HistoryScope: &usageevent.CredentialScopeLocator{}},
		{RequestIndex: 2, FromMS: 30, ToMS: 50, HistoryScope: &usageevent.CredentialScopeLocator{}},
	}
	got := accountWindowCoverageIncomplete(windows, coverage, true, queries, func(int64, int64) (bool, error) {
		t.Fatal("a known deletion endpoint needs no lookup")
		return false, nil
	})
	if got[0] || got[1] || !got[2] {
		t.Fatalf("only the overlapping raw history slice should be incomplete: %v", got)
	}
}

func TestProjectedWindowCoverageSparseHistorySlices(t *testing.T) {
	windows := []AccountWindowUsageTarget{{FromMS: 1, ToMS: 100}, {FromMS: 1, ToMS: 100}, {FromMS: 1, ToMS: 100}}
	coverage := store.UsageArchiveRawCoverage{RawDeletedEventCount: 3, MinDeletedTimestampMS: 10, MaxDeletedTimestampMS: 90}
	history := &usageevent.CredentialScopeLocator{}
	queries := []store.AccountWindowUsageQuery{
		{RequestIndex: 0, FromMS: 11, ToMS: 50, HistoryScope: history},
		{RequestIndex: 1, FromMS: 11, ToMS: 50, HistoryScope: history},
		{RequestIndex: 1, FromMS: 50, ToMS: 90, HistoryScope: history},
		{RequestIndex: 1, FromMS: 60, ToMS: 70, HistoryScope: history},
		{RequestIndex: 2, FromMS: 50, ToMS: 90},
	}
	calls := 0
	got := accountWindowCoverageIncomplete(windows, coverage, true, queries, func(from, to int64) (bool, error) {
		calls++
		return from <= 50 && 50 < to, nil
	})
	if got[0] || !got[1] || got[2] || calls != 2 {
		t.Fatalf("history flags %v, probes %d; want [false true false], 2 distinct probes", got, calls)
	}
}

func TestAccountWindowCoverageUnavailable(t *testing.T) {
	db, sqlDB := openMonitoringTestStoreWithSQL(t)
	if _, err := sqlDB.Exec(`drop table usage_archive_deleted_coverage_daily`); err != nil {
		t.Fatal(err)
	}
	windows := []AccountWindowUsageTarget{{FromMS: 1, ToMS: 2}, {FromMS: 3, ToMS: 4}}
	if got := New(db).accountWindowCoverage(context.Background(), windows, true, nil); !got[0] || !got[1] {
		t.Fatalf("unavailable coverage should flag every window: %v", got)
	}
}

func TestAccountWindowUsageReportsMarkedCoverageWithoutChangingTotals(t *testing.T) {
	sqlDB, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db := store.New(sqlDB)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	base := time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	event := monitoringEvent("marked-window", base+1000, "model", "auth-1", "source", false, 10, 2, 0, 0, 12, nil)
	event.AuthFileSnapshot = "codex.json"
	event.AuthProviderSnapshot = "claude"
	event.Provider = "claude"
	if _, err := db.InsertEvents(ctx, []usage.Event{event}); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `insert into usage_coverage_incomplete_days
		(day, reason, source, recorded_at_ms) values ('2026-08-10', 'reconcile_mismatch', 'upgrade_reconcile', 1)`); err != nil {
		t.Fatal(err)
	}
	target := AccountWindowUsageTarget{RowKey: "row", WindowKey: "5h", FromMS: base, ToMS: base + 2000, AuthProviderSnapshot: "claude", AuthIndex: "auth-1", AuthFileSnapshot: "codex.json", AccountSnapshot: "user@example.com"}
	empty := target
	empty.WindowKey = "week"
	empty.FromMS, empty.ToMS = base+3000, base+4000
	outside := target
	outside.WindowKey = "previous"
	outside.FromMS, outside.ToMS = base-2000, base
	response, err := New(db).AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: []AccountWindowUsageTarget{target, empty, outside}})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 3 || !response.Items[0].CoverageIncomplete || !response.Items[0].Matched || response.Items[0].TotalRequests != 1 || response.Items[0].TotalTokens != 12 || !response.Items[1].CoverageIncomplete || response.Items[1].Matched || response.Items[2].CoverageIncomplete {
		t.Fatalf("unexpected window items: %+v", response.Items)
	}
	encoded, err := json.Marshal(response.Items[2])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["coverage_incomplete"]; ok {
		t.Fatalf("complete item should omit coverage_incomplete: %s", encoded)
	}
}

func TestAccountWindowUsageRetainedProjectionAndRawFallback(t *testing.T) {
	sqlDB, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db := store.New(sqlDB)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	base := time.Now().UnixMilli() - 60_000
	c := lineageFixtureCredential{"claude", "old.json", "old", "new.json", "new", "", ""}
	if _, err := db.InsertEvents(ctx, []usage.Event{c.event("archived-window", base+1000, false), c.event("retained-window", base+3000, false)}); err != nil {
		t.Fatal(err)
	}
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	archiveMonitoringEventsThrough(t, ctx, db, base+2000)
	windows := []AccountWindowUsageTarget{c.window("5h", base, base+2000), c.window("week", base+2000, base+4000)}
	projection, err := New(db).AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: windows})
	if err != nil || len(projection.Items) != 2 {
		t.Fatalf("projected windows = %+v, %v", projection, err)
	}
	if projection.Items[0].CoverageIncomplete || projection.Items[0].TotalRequests != 1 || projection.Items[1].CoverageIncomplete || projection.Items[1].TotalRequests != 1 {
		t.Fatalf("projected windows = %+v", projection.Items)
	}
	if _, err := sqlDB.ExecContext(ctx, `update usage_monitoring_rollup_state set schema_version = 0 where rollup_name = 'projection_v1'`); err != nil {
		t.Fatal(err)
	}
	fallback, err := New(db).AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: windows})
	if err != nil || len(fallback.Items) != 2 {
		t.Fatalf("raw windows = %+v, %v", fallback, err)
	}
	if !fallback.Items[0].CoverageIncomplete || fallback.Items[0].Matched || fallback.Items[1].CoverageIncomplete || fallback.Items[1].TotalRequests != 1 {
		t.Fatalf("raw windows = %+v", fallback.Items)
	}
}

func TestAccountWindowUsageSparseArchiveRawFallback(t *testing.T) {
	db, sqlDB := openMonitoringTestStoreWithSQL(t)
	ctx := context.Background()
	d0 := time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	day := 24 * time.Hour.Milliseconds()
	d1, d2, d3, d4 := d0+day, d0+2*day, d0+3*day, d0+4*day
	c := lineageFixtureCredential{"claude", "old.json", "old", "new.json", "new", "", ""}
	if _, err := db.InsertEvents(ctx, []usage.Event{
		c.event("del-left", d0+1000, false),
		c.event("del-mid", d2+500, false),
		c.event("del-right", d4+1000, false),
	}); err != nil {
		t.Fatal(err)
	}
	catchUpMonitoringArchiveDeleteReadiness(t, ctx, db)
	archiveMonitoringEventsThrough(t, ctx, db, d4+2000)

	if _, err := db.InsertEvents(ctx, []usage.Event{c.event("keep-mid", d2+1500, false)}); err != nil {
		t.Fatal(err)
	}
	catchUpLineageMonitoringRollups(t, ctx, db, d4+3000)
	if _, err := sqlDB.ExecContext(ctx, `insert into usage_coverage_incomplete_days
		(day, reason, source, recorded_at_ms) values ('2026-08-13', 'reconcile_mismatch', 'upgrade_reconcile', 1)`); err != nil {
		t.Fatal(err)
	}

	windows := []AccountWindowUsageTarget{
		c.window("left-del", d0, d0+2000),
		c.window("mid-empty", d1, d1+2000),
		c.window("mid-del", d2, d2+1000),
		c.window("mid-clean", d2+1000, d2+2000),
		c.window("mid-marked", d3, d3+2000),
		c.window("right-del", d4, d4+2000),
	}
	check := func(label string, wantInc []bool, wantReq []int64) {
		t.Helper()
		res, err := New(db).AccountWindowUsage(ctx, AccountWindowUsageRequest{Windows: windows})
		if err != nil || len(res.Items) != len(windows) {
			t.Fatalf("%s = %+v, %v", label, res, err)
		}
		for i, item := range res.Items {
			if item.CoverageIncomplete != wantInc[i] || item.TotalRequests != wantReq[i] || item.Matched != (wantReq[i] > 0) {
				t.Fatalf("%s[%d] (%s) = %+v, want incomplete=%v req=%d", label, i, item.WindowKey, item, wantInc[i], wantReq[i])
			}
		}
	}
	check("projected", []bool{false, false, false, false, true, false}, []int64{1, 0, 1, 1, 0, 1})

	if _, err := sqlDB.ExecContext(ctx, `update usage_monitoring_rollup_state set schema_version = 0 where rollup_name = 'projection_v1'`); err != nil {
		t.Fatal(err)
	}
	check("raw-fallback", []bool{true, false, true, false, true, true}, []int64{0, 0, 0, 1, 0, 0})
}
