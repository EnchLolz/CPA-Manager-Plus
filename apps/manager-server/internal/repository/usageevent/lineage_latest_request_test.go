package usageevent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestLineageRecentRequestsAndBucketsDeduplicateBoundedBranches(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		t.Run(fmt.Sprintf("indexed=%v", indexed), func(t *testing.T) {
			t.Parallel()
			db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "lineage.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx := context.Background()
			if indexed {
				if err := sqliterepo.RunDerivedStartupMaintenance(ctx, db); err != nil {
					t.Fatal(err)
				}
			}
			repo := &repository{db: db}
			base := int64(1_800_000_000_000)
			from, until := base+4, base+7
			events := []usage.Event{
				latestAccountRequestEvent("before", from-1, "old.json", "old", ""),
				latestAccountRequestEvent("lower", from, "old.json", "old", ""),
				latestAccountRequestEvent("upper-legacy", until, "", "old", "old.json"),
				latestAccountRequestEvent("head", until, "new.json", "new", ""),
				latestAccountRequestEvent("after", until+1, "old.json", "old", ""),
				latestAccountRequestEvent("other-provider", until, "old.json", "old", ""),
			}
			for i := range events {
				events[i].Provider = "claude"
			}
			events[2].Failed = true
			events[5].Provider = "codex"
			if _, err := repo.InsertBatch(ctx, events); err != nil {
				t.Fatal(err)
			}
			ancestor := LatestAccountRequestQuery{RequestIndex: 7, AuthFileSnapshot: "old.json", AuthIndex: "old", Provider: "claude", MatchProvider: true, MinTimestampMS: &from, MaxTimestampMS: &until}
			targets := []LatestAccountRequestQuery{{RequestIndex: 7, AuthFileSnapshot: "new.json", AuthIndex: "new"}}
			for range latestRequestTargetBatchSize + 1 {
				targets = append(targets, ancestor)
			}
			requests, err := repo.RecentAccountRequests(ctx, targets, 2)
			if err != nil || len(requests) != 2 || requests[0].Failed || !requests[1].Failed || requests[1].TimestampMS != until {
				t.Fatalf("deduped top 2 at equal timestamps = %+v, %v", requests, err)
			}
			requests, err = repo.RecentAccountRequests(ctx, targets, 5)
			if err != nil || len(requests) != 3 || requests[2].TimestampMS != from {
				t.Fatalf("inclusive lower bound = %+v, %v", requests, err)
			}
			buckets, err := repo.RecentAccountRequestBuckets(ctx, targets, base, base+10, 10)
			if err != nil || len(buckets) != 1 || buckets[0].RequestIndex != 7 || buckets[0].SuccessCalls != 2 || buckets[0].FailureCalls != 1 {
				t.Fatalf("deduped buckets = %+v, %v", buckets, err)
			}
			pre, post := ancestor, ancestor
			pre.MaxTimestampMS = &base
			post.MinTimestampMS = &until
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			buckets, err = repo.RecentAccountRequestBuckets(cancelled, []LatestAccountRequestQuery{pre, post}, base+1, until, 10)
			if err != nil || len(buckets) != 0 {
				t.Fatalf("disjoint branches should not execute SQL: %+v, %v", buckets, err)
			}
		})
	}
}

func TestLineageLatestRequestTimestampRangeUsesCompositeIndexes(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sqliterepo.RunDerivedStartupMaintenance(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	minMS, maxMS := int64(100), int64(200)
	target := LatestAccountRequestQuery{AuthFileSnapshot: "old.json", AuthIndex: "old", Provider: "claude", MatchProvider: true, RequireAuthIndex: true, MinTimestampMS: &minMS, MaxTimestampMS: &maxMS}
	for _, tc := range []struct {
		index, key string
		predicates []latestRequestPredicate
	}{
		{latestRequestAuthFileIndex, "auth_file_snapshot=?", snapshotLatestRequestPredicates(target.AuthFileSnapshot, target.AuthIndex)},
		{latestRequestSourceIndex, "source=?", legacyLatestRequestPredicates(target.AuthFileSnapshot, target.AuthIndex)},
	} {
		for _, predicate := range withLatestRequestIdentity(tc.predicates, target) {
			rows, err := db.Query("explain query plan "+latestRequestByPredicateSQL(predicate), append(predicate.args, 10)...)
			if err != nil {
				t.Fatal(err)
			}
			var details []string
			for rows.Next() {
				var a, b, c int
				var detail string
				if err := rows.Scan(&a, &b, &c, &detail); err != nil {
					t.Fatal(err)
				}
				details = append(details, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			plan := strings.Join(details, " ")
			t.Log(plan)
			for _, part := range []string{tc.index, tc.key, "auth_index=?", "timestamp_ms>?", "timestamp_ms<?"} {
				if !strings.Contains(plan, part) {
					t.Fatalf("plan does not contain %q: %s", part, plan)
				}
			}
			if strings.Contains(plan, "TEMP B-TREE") {
				t.Fatalf("index should supply Top-N order: %s", plan)
			}
		}
	}
}

func TestSameFilenameRecentRequestsRejectBlankAuthIndex(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		t.Run(fmt.Sprintf("indexed=%v", indexed), func(t *testing.T) {
			ctx := context.Background()
			db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if indexed {
				if err := sqliterepo.RunDerivedStartupMaintenance(ctx, db); err != nil {
					t.Fatal(err)
				}
			}
			repo := New(db)
			from, until := int64(1_800_000_000_000), int64(1_800_000_000_099)
			events := []usage.Event{
				latestAccountRequestEvent("blank-snapshot-index", from, "old.json", "", ""),
				latestAccountRequestEvent("blank-legacy-index", from, "", "", "old.json"),
			}
			for i := range events {
				events[i].Provider = "claude"
			}
			if _, err := repo.InsertBatch(ctx, events); err != nil {
				t.Fatal(err)
			}
			ancestor := LatestAccountRequestQuery{AuthFileSnapshot: "old.json", AuthIndex: "old", Provider: "claude", MatchProvider: true, RequireAuthIndex: true, MinTimestampMS: &from, MaxTimestampMS: &until}
			canonical := LatestAccountRequestQuery{AuthFileSnapshot: "Old.json", AuthIndex: "new", RequireAuthIndex: true}
			targets := []LatestAccountRequestQuery{canonical, ancestor}
			top, err := repo.RecentAccountRequests(ctx, targets, 10)
			if err != nil || len(top) != 0 {
				t.Fatalf("same-filename Top-N = %+v, %v", top, err)
			}
			buckets, err := repo.RecentAccountRequestBuckets(ctx, targets, from, until+1, 100)
			if err != nil || len(buckets) != 0 {
				t.Fatalf("same-filename buckets = %+v, %v", buckets, err)
			}
			canonical.RequireAuthIndex = false
			buckets, err = repo.RecentAccountRequestBuckets(ctx, []LatestAccountRequestQuery{canonical}, from, until+1, 100)
			if err != nil || len(buckets) != 1 || buckets[0].SuccessCalls != 2 {
				t.Fatalf("canonical buckets = %+v, %v", buckets, err)
			}
		})
	}
}
