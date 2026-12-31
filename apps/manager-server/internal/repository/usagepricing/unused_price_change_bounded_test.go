package usagepricing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func openBoundedPriceTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func execBoundedPriceTest(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.Exec(statement, args...); err != nil {
		t.Fatal(err)
	}
}

func TestBoundedHistoricalUsageEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows []string
		want historicalUsageEvidence
	}{
		{"empty", nil, historicalUsageAbsent},
		{"below budget", []string{"('other', '', '')"}, historicalUsageAbsent},
		{"exact budget", []string{"('other', '', '')", "('display', 'other', '')", "('target', 'other', '')"}, historicalUsageAbsent},
		{"over budget", []string{"('other', '', '')", "('other', '', '')", "('other', '', '')", "('other', '', '')"}, historicalUsageUnknown},
		{"target past budget", []string{"('other', '', '')", "('other', '', '')", "('other', '', '')", "('display', 'target(high)', '')"}, historicalUsageUnknown},
		{"resolved", []string{"('other', 'other', 'target')"}, historicalUsagePresent},
		{"requested normalized", []string{"('display', 'target(high)', 'other')"}, historicalUsagePresent},
		{"requested exact", []string{"('display', 'target', 'other')"}, historicalUsagePresent},
		{"legacy null fallback", []string{"('target', NULL, NULL)"}, historicalUsagePresent},
		{"unknown suffix", []string{"('display', 'target(unknown)', '')"}, historicalUsageAbsent},
		{"case preserved", []string{"('TARGET', '', '')"}, historicalUsageAbsent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openBoundedPriceTestDB(t)
			execBoundedPriceTest(t, db, "create table usage_events(id integer primary key, model text, requested_model text, resolved_model text)")
			for _, row := range tc.rows {
				execBoundedPriceTest(t, db, "insert into usage_events(model, requested_model, resolved_model) values "+row)
			}
			ctx := context.Background()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			got, err := boundedHistoricalUsageTx(ctx, tx, `["target"]`, 3)
			if err != nil || got != tc.want {
				t.Fatalf("evidence=%v err=%v, want %v", got, err, tc.want)
			}
			// Compare all complete proofs to the actual existing SQL oracle.
			oracle, err := usageEventsHaveAnyTargetModelTx(ctx, tx, `["target"]`)
			if err != nil || (got == historicalUsageAbsent && oracle) || (got == historicalUsagePresent && !oracle) {
				t.Fatalf("oracle=%v err=%v for evidence=%v", oracle, err, got)
			}
		})
	}
}

func TestBoundedHistoricalUsagePropagatesSQLError(t *testing.T) {
	db := openBoundedPriceTestDB(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if got, err := boundedHistoricalUsageTx(ctx, tx, `["target"]`, 3); err == nil || got != historicalUsageUnknown {
		t.Fatalf("missing table: evidence=%v err=%v", got, err)
	}
}

func seedBoundedRestampTest(t *testing.T, db *sql.DB, nonLeadingPK bool) {
	t.Helper()
	for _, group := range stateARestampGroups() {
		oldRev := group.revisionFor("old")
		newRev := group.revisionFor("new")
		execBoundedPriceTest(t, db, "create table "+group.stateTable+"(rollup_name text primary key, schema_version integer, status text, structure_revision text, updated_at_ms integer)")
		execBoundedPriceTest(t, db, "insert into "+group.stateTable+" values (?, ?, 'ready', ?, 0)", group.rollupName, group.schema, oldRev)
		for _, table := range group.tables {
			primaryKey := "structure_revision, k"
			if nonLeadingPK {
				primaryKey = "k, structure_revision"
			}
			execBoundedPriceTest(t, db, "create table "+table.name+"(structure_revision text, k integer, calls integer, primary key("+primaryKey+"))")
			execBoundedPriceTest(t, db, "create index "+table.index+" on "+table.name+"(structure_revision, k)")
			execBoundedPriceTest(t, db, "insert into "+table.name+" values (?, 1, 3), (?, 1, 99)", oldRev, newRev)
		}
	}
}

func TestBoundedStateARestampSharedBudget(t *testing.T) {
	for _, tc := range []struct {
		name         string
		budget       int
		missingIndex bool
		nonLeadingPK bool
		failUpdate   bool
		wantAdvance  bool
	}{
		{name: "below total", budget: 9},
		{name: "exact total", budget: 10, wantAdvance: true},
		{name: "above total", budget: 11, wantAdvance: true},
		{name: "deferred secondary index", budget: 10, missingIndex: true, wantAdvance: true},
		{name: "no eligible last index", budget: 10, missingIndex: true, nonLeadingPK: true},
		{name: "last update failure", budget: 10, failUpdate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openBoundedPriceTestDB(t)
			seedBoundedRestampTest(t, db, tc.nonLeadingPK)
			groups := stateARestampGroups()
			lastGroup := groups[len(groups)-1]
			last := lastGroup.tables[len(lastGroup.tables)-1]
			if tc.missingIndex {
				execBoundedPriceTest(t, db, "drop index "+last.index)
			}
			if tc.failUpdate {
				execBoundedPriceTest(t, db, "create trigger fail_restamp before update on "+last.name+" begin select raise(abort, 'injected restamp failure'); end")
			}
			ctx := context.Background()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			err = boundedStateARestampTx(ctx, tx, "old", "new", 123, tc.budget)
			if tc.failUpdate {
				if err == nil {
					t.Fatal("expected injected error")
				}
				if err := tx.Rollback(); err != nil {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			for _, group := range groups {
				oldRev := group.revisionFor("old")
				newRev := group.revisionFor("new")
				var revision string
				if err := db.QueryRow("select structure_revision from "+group.stateTable+" where rollup_name=?", group.rollupName).Scan(&revision); err != nil {
					t.Fatal(err)
				}
				wantRevision := oldRev
				if tc.wantAdvance {
					wantRevision = newRev
				}
				if revision != wantRevision {
					t.Fatalf("%s revision=%q want %q", group.stateTable, revision, wantRevision)
				}
				for _, table := range group.tables {
					var oldRows, newRows, newCalls int
					query := fmt.Sprintf("select count(case when structure_revision=? then 1 end), count(case when structure_revision=? then 1 end), sum(case when structure_revision=? then calls else 0 end) from %s", table.name)
					if err := db.QueryRow(query, oldRev, newRev, newRev).Scan(&oldRows, &newRows, &newCalls); err != nil {
						t.Fatal(err)
					}
					if tc.wantAdvance {
						if oldRows != 0 || newRows != 1 || newCalls != 3 {
							t.Fatalf("%s: old=%d new=%d calls=%d", table.name, oldRows, newRows, newCalls)
						}
					} else if oldRows != 1 || newRows != 1 || newCalls != 99 {
						t.Fatalf("%s: partial modification: old=%d new=%d calls=%d", table.name, oldRows, newRows, newCalls)
					}
				}
			}
		})
	}
}

func TestBoundedStateACancellationIsNotBudgetFallback(t *testing.T) {
	db := openBoundedPriceTestDB(t)
	execBoundedPriceTest(t, db, "create table usage_events(id integer primary key, model text, requested_model text, resolved_model text)")
	execBoundedPriceTest(t, db, "insert into usage_events values (1, 'other', '', '')")
	seedBoundedRestampTest(t, db, false)
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name    string
		targets string
		budget  int
	}{
		{"normal query", `["target"]`, 3},
		{"zero row budget", `["target"]`, 0},
		{"target bytes budget", strings.Repeat("x", stateATargetBytesBudget+1), 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := boundedHistoricalUsageTx(ctx, tx, tc.targets, tc.budget)
			if got != historicalUsageUnknown || !errors.Is(err, context.Canceled) {
				t.Fatalf("evidence=%v err=%v; cancellation must propagate", got, err)
			}
		})
	}
	if err := boundedStateARestampTx(ctx, tx, "old", "new", 123, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("restamp cancellation: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, group := range stateARestampGroups() {
		wantRev := group.revisionFor("old")
		var revision string
		if err := db.QueryRow("select structure_revision from "+group.stateTable+" where rollup_name=?", group.rollupName).Scan(&revision); err != nil || revision != wantRev {
			t.Fatalf("canceled state: revision=%q want %q err=%v", revision, wantRev, err)
		}
	}
}
