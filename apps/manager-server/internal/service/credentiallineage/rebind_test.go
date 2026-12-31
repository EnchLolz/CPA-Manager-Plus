package credentiallineage_test

import (
	"context"
	"reflect"
	"testing"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	repository "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	service "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
)

func TestServiceRuntimeRebindAndReplay(t *testing.T) {
	ctx := context.Background()
	db := openServiceTestDB(t)
	repo := repository.New(db)
	svc := service.New(repo, fixedClock(5000))
	if _, _, err := repo.UpsertLink(ctx, domain.LineageLink{
		Provider: "codex", CredentialKind: domain.CredentialKindOAuthFile, ProvenanceKind: domain.ProvenanceUpgradeVerified,
		UpgradeOperationID: 7, DestinationRuntimeGeneration: "12", UpgradeAttempt: "attempt-A",
		OldFileName: "old.json", OldAuthIndex: "old", NewFileName: "new.json", NewAuthIndex: "new",
		ValidFromMS: 10, ValidUntilMS: 30,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into account_action_candidates (action_type, status, auth_file_name, auth_index, auto_disable_eligible,
		first_seen_at_ms, last_seen_at_ms, created_at_ms, updated_at_ms) values ('disable','pending','old.json','old',1,20,20,20,20)`); err != nil {
		t.Fatal(err)
	}
	opts := domain.RebindRuntimeStateOptions{DryRun: true, ProvenanceFilter: domain.ProvenanceUpgradeVerified,
		UpgradeOperationID: 7, DestinationRuntimeGeneration: "12", UpgradeAttempt: "attempt-A"}
	preview, err := svc.RebindRuntimeState(ctx, opts)
	if err != nil || len(preview.Items) != 1 || preview.Items[0].CreatedAtMS != 5000 || preview.Status() != "dry_run" {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if replay, err := svc.SummarizeRuntimeRebindsForOperation(ctx, 7, "attempt-A", "12"); err != nil || replay.Recorded {
		t.Fatalf("preview wrote a run: %+v, %v", replay, err)
	}
	opts.DryRun, opts.NowMS = false, 4000
	report, err := svc.RebindRuntimeState(ctx, opts)
	if err != nil || report.ReboundCount != 1 || report.Items[0].CreatedAtMS != 4000 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	replayed, err := svc.SummarizeRuntimeRebindsForOperation(ctx, 7, "attempt-A", "12")
	if err != nil || !reflect.DeepEqual(replayed, report) {
		t.Fatalf("replay = %+v, %v; want %+v", replayed, err, report)
	}
	if err := svc.RecordRuntimeRebindRunFailure(ctx, 7, "attempt-A", "13", 0); err != nil {
		t.Fatal(err)
	}
	replayed, err = svc.SummarizeRuntimeRebindsForOperation(ctx, 7, "attempt-A", "")
	if err != nil || !replayed.Recorded || replayed.Status() != "failed_nonblocking" || len(replayed.Items) != 0 {
		t.Fatalf("latest replay = %+v, %v", replayed, err)
	}
	var updated int64
	if err := db.QueryRow(`select updated_at_ms from upgrade_credential_runtime_rebind_runs where destination_runtime_generation = '13'`).Scan(&updated); err != nil || updated != 5000 {
		t.Fatalf("failure timestamp = %d, %v; want service clock", updated, err)
	}
}

func TestUninitializedServiceRuntimeRebind(t *testing.T) {
	ctx := context.Background()
	for _, svc := range []*service.Service{nil, {}} {
		if _, err := svc.RebindRuntimeState(ctx, domain.RebindRuntimeStateOptions{}); err == nil {
			t.Fatal("expected uninitialized rebind error")
		}
		if _, err := svc.SummarizeRuntimeRebindsForOperation(ctx, 0, "", ""); err == nil {
			t.Fatal("expected uninitialized audit error")
		}
		if err := svc.RecordRuntimeRebindRunFailure(ctx, 7, "attempt-A", "13", 0); err == nil {
			t.Fatal("expected uninitialized failure recorder error")
		}
		if err := svc.MaterializeLegacyRuntimeRebindCheckpoint(ctx, 7, "attempt-A", "13", nil); err == nil {
			t.Fatal("expected uninitialized materialize checkpoint error")
		}
	}
}
