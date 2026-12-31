package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestOnlineDerivedPlanAndSingleStep(t *testing.T) {
	ctx := t.Context()
	db, err := Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := RunDerivedStartupMaintenance(ctx, db); err != nil {
		t.Fatal(err)
	}
	statements := []string{
		`create unique index idx_account_action_candidates_pending_file_action on account_action_candidates(id)`,
		`create unique index idx_quota_cooldowns_active_owner on quota_cooldowns(id)`,
		`drop index idx_usage_events_request_id`,
		`drop index idx_usage_events_timestamp`,
		`create table retained (ts integer)`,
		`create index IDX_USAGE_EVENTS_TIMESTAMP on retained(ts)`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := recordDeferredDerivedIndex(ctx, db, "idx_usage_events_request_id", "usage_events", DerivedMaintenanceReasonDeferredIndexes); err != nil {
		t.Fatal(err)
	}
	plan, err := ReadDerivedMaintenancePlan(ctx, db)
	if err != nil || !slices.Equal(plan.OnlineIndexes, []string{"idx_usage_events_request_id"}) || plan.OfflineOnlyCount != 3 || plan.Status.DeferredIndexes != 4 || !plan.Status.Required {
		t.Fatalf("maintenance plan: %+v, %v", plan, err)
	}
	for _, name := range []string{"idx_usage_events_timestamp", "idx_quota_cooldowns_active_identity", "idx_account_action_candidates_pending_identity_action", "unlisted"} {
		if err := PrepareSingleDerivedIndex(ctx, db, name); err == nil {
			t.Fatalf("non-online index accepted: %s", name)
		}
	}
	if _, err := db.Exec(`create trigger reject_ledger_change before delete on usage_derived_deferred_indexes begin select raise(abort,'test rollback'); end`); err != nil {
		t.Fatal(err)
	}
	if err := PrepareSingleDerivedIndex(ctx, db, "idx_usage_events_request_id"); err == nil {
		t.Fatal("expected ledger update failure")
	}
	plan, err = ReadDerivedMaintenancePlan(ctx, db)
	if err != nil || len(plan.OnlineIndexes) != 1 {
		t.Fatalf("index survived rolled-back ledger update: %+v, %v", plan, err)
	}
	if _, err := db.Exec(`drop trigger reject_ledger_change`); err != nil {
		t.Fatal(err)
	}
	if err := PrepareSingleDerivedIndex(ctx, db, "idx_usage_events_request_id"); err != nil {
		t.Fatal(err)
	}
	plan, err = ReadDerivedMaintenancePlan(ctx, db)
	if err != nil || len(plan.OnlineIndexes) != 0 || plan.OfflineOnlyCount != 3 || !plan.Status.Required {
		t.Fatalf("after completing online step: %+v, %v", plan, err)
	}
	var ledgerRows int
	if err := db.QueryRow(`select count(*) from usage_derived_deferred_indexes where index_name = 'idx_usage_events_request_id'`).Scan(&ledgerRows); err != nil || ledgerRows != 0 {
		t.Fatalf("pending row count = %d, %v", ledgerRows, err)
	}
}
