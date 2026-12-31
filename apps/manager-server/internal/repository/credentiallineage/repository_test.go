package credentiallineage_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "lineage.sqlite"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestSourceInventoryCaptureLifecycle(t *testing.T) {
	ctx := context.Background()
	repo := credentiallineage.New(openTestDB(t))

	latest, err := repo.LatestSourceInventoryCapture(ctx, 1)
	if err != nil {
		t.Fatalf("LatestSourceInventoryCapture(empty): %v", err)
	}
	if latest != nil {
		t.Fatalf("expected nil capture on empty DB, got %+v", latest)
	}

	cap1 := domain.InventoryCapture{
		CaptureID:          "src-inv-1000-000000000001",
		UpgradeOperationID: 1,
		SourceBaseURL:      "http://127.0.0.1:8317",
		CapturedAtMS:       1000,
		Items: []domain.InventoryObservation{
			{
				SourceAuthID:      "codex-tom.json",
				AuthIndex:         "old-codex-1",
				Provider:          "codex",
				PhysicalName:      "codex-tom.json",
				AccountSnapshot:   "tom@example.com",
				AccountIDSnapshot: "ws-tom",
				CredentialKind:    domain.CredentialKindOAuthFile,
				FileBackedProven:  true,
				FileSizeBytes:     100,
				FileModTimeMS:     900,
			},
			{
				SourceAuthID:        "virtual-1",
				AuthIndex:           "old-virtual-1",
				Provider:            "antigravity",
				PhysicalName:        "multi.json",
				BackingSourceName:   "backing.json",
				MemberDiscriminator: "id:virtual-1",
				CredentialKind:      domain.CredentialKindPluginVirtual,
				RuntimeOnly:         true,
			},
		},
	}

	if err := repo.SaveSourceInventoryCapture(ctx, cap1); err != nil {
		t.Fatalf("SaveSourceInventoryCapture(cap1): %v", err)
	}
	// Idempotent save with same capture_id and identical items.
	if err := repo.SaveSourceInventoryCapture(ctx, cap1); err != nil {
		t.Fatalf("idempotent SaveSourceInventoryCapture(cap1): %v", err)
	}

	// Mutating items under the same capture_id must fail closed.
	mutated := cap1
	mutated.Items = append([]domain.InventoryObservation{}, cap1.Items...)
	mutated.Items[0].AuthIndex = "different-auth-index"
	if err := repo.SaveSourceInventoryCapture(ctx, mutated); !errors.Is(err, domain.ErrLineageConflict) {
		t.Fatalf("expected ErrLineageConflict on mutated capture_id, got %v", err)
	}

	for _, change := range []func(*domain.InventoryCapture){
		func(c *domain.InventoryCapture) { c.UpgradeOperationID++ },
		func(c *domain.InventoryCapture) { c.CapturedAtMS++ },
		func(c *domain.InventoryCapture) { c.SourceBaseURL = "https://other.example.com" },
		func(c *domain.InventoryCapture) { c.Items[0].CapturedAtMS = 1010 },
		func(c *domain.InventoryCapture) { c.Items[0].UpgradeOperationID = 2 },
	} {
		changed := cap1.Normalize()
		change(&changed)
		if err := repo.SaveSourceInventoryCapture(ctx, changed); !errors.Is(err, domain.ErrInvalidLineage) {
			t.Fatalf("expected invalid capture when headers and observations disagree: %v", err)
		}
	}

	cap2 := domain.InventoryCapture{
		CaptureID:          "src-inv-2000-000000000002",
		UpgradeOperationID: 1,
		SourceBaseURL:      "http://127.0.0.1:8317",
		CapturedAtMS:       2000,
		Items: []domain.InventoryObservation{
			{
				SourceAuthID: "gemini-a.json",
				AuthIndex:    "old-gemini-1",
				Provider:     "gemini",
				PhysicalName: "gemini-a.json",
			},
		},
	}
	if err := repo.SaveSourceInventoryCapture(ctx, cap2); err != nil {
		t.Fatalf("SaveSourceInventoryCapture(cap2): %v", err)
	}

	latest, err = repo.LatestSourceInventoryCapture(ctx, 1)
	if err != nil {
		t.Fatalf("LatestSourceInventoryCapture: %v", err)
	}
	if latest == nil || latest.CaptureID != cap2.CaptureID || len(latest.Items) != 1 {
		t.Fatalf("unexpected latest capture: %+v", latest)
	}

	items1, err := repo.ListSourceInventoryByCapture(ctx, cap1.CaptureID)
	if err != nil {
		t.Fatalf("ListSourceInventoryByCapture(cap1): %v", err)
	}
	if len(items1) != 2 {
		t.Fatalf("len(items1) = %d, want 2", len(items1))
	}
}

func TestUpsertRevokeCycleForkAndAncestors(t *testing.T) {
	ctx := context.Background()
	repo := credentiallineage.New(openTestDB(t))

	linkAB := domain.LineageLink{
		Provider:        "antigravity",
		CredentialKind:  domain.CredentialKindOAuthFile,
		OldAuthIndex:    "idx-A",
		OldFileName:     "acct.json",
		NewAuthIndex:    "idx-B",
		NewFileName:     "acct.json",
		AccountSnapshot: "alice@example.com",
		ProvenanceKind:  domain.ProvenanceOperatorConfirmed,
		ValidFromMS:     100,
		ValidUntilMS:    200,
		EvidenceSummary: "mode=operator_confirmed",
		CreatedAtMS:     1000,
		UpdatedAtMS:     1000,
	}

	savedAB, created, err := repo.UpsertLink(ctx, linkAB)
	if err != nil || !created {
		t.Fatalf("UpsertLink(A->B) = (%+v, %v, %v), want created=true", savedAB, created, err)
	}

	// Idempotent retry upgrades operator_confirmed -> upgrade_verified and updates fields.
	retryAB := linkAB
	retryAB.ProvenanceKind = domain.ProvenanceUpgradeVerified
	retryAB.OldSourceAuthID = "OldSource-ID"
	retryAB.NewSourceAuthID = "NewSource-ID"
	retryAB.SourceCaptureID = "src-inv-1000-000000000001"
	retryAB.SourceDigest = strings.Repeat("a", 64)
	retryAB.UpgradeOperationID = 1
	retryAB.UpgradeAttempt = "attempt-1"
	retryAB.ValidFromMS = 90
	retryAB.ValidUntilMS = 210
	retryAB.EvidenceSummary = "mode=upgrade_verified"
	retryAB.UpdatedAtMS = 1100
	updatedAB, created, err := repo.UpsertLink(ctx, retryAB)
	if err != nil || created {
		t.Fatalf("UpsertLink(retry A->B) = (%+v, %v, %v), want created=false", updatedAB, created, err)
	}
	if updatedAB.ProvenanceKind != domain.ProvenanceUpgradeVerified || updatedAB.UpdatedAtMS != 1100 || updatedAB.ValidFromMS != 90 || updatedAB.ID != savedAB.ID ||
		updatedAB.OldSourceAuthID != retryAB.OldSourceAuthID || updatedAB.NewSourceAuthID != retryAB.NewSourceAuthID {
		t.Fatalf("unexpected merged link: %+v", updatedAB)
	}

	// Downgrade attempt (upgrade_verified -> operator_confirmed) must preserve upgrade_verified.
	downgrade := linkAB
	downgrade.ProvenanceKind = domain.ProvenanceOperatorConfirmed
	downgrade.UpdatedAtMS = 1200
	downgrade.AccountSnapshot = "different@example.com"
	downgrade.UpgradeOperationID = 42
	downgrade.SourceDigest = strings.Repeat("b", 64)
	downgrade.EvidenceSummary = "mode=operator_confirmed;reason_code=different"
	downgrade.ValidFromMS, downgrade.ValidUntilMS = 1, 2
	preserved, created, err := repo.UpsertLink(ctx, downgrade)
	if err != nil || created {
		t.Fatalf("UpsertLink(downgrade check) err=%v created=%v", err, created)
	}
	if !reflect.DeepEqual(preserved, updatedAB) {
		t.Fatalf("operator confirmation changed verified evidence: %+v vs %+v", preserved, updatedAB)
	}
	verifiedAgain := retryAB
	verifiedAgain.UpgradeOperationID = 2
	verifiedAgain.SourceCaptureID = "src-inv-2000-000000000002"
	verifiedAgain.SourceDigest = strings.Repeat("c", 64)
	verifiedAgain.ValidFromMS, verifiedAgain.ValidUntilMS = 0, 0
	verifiedAgain.AccountSnapshot, verifiedAgain.EvidenceSummary, verifiedAgain.UpgradeAttempt = "", "", ""
	replaced, created, err := repo.UpsertLink(ctx, verifiedAgain)
	want := verifiedAgain.Normalize()
	want.ID = savedAB.ID
	if err != nil || created || !reflect.DeepEqual(replaced, want) {
		t.Fatalf("verified evidence was not replaced as a unit: got %+v; want %+v (created=%v err=%v)", replaced, want, created, err)
	}

	// Fork rejection uses normalized auth index and exact filename.
	fork := linkAB
	fork.OldAuthIndex = "IDX-a"
	fork.NewAuthIndex = "idx-Z"
	if _, _, err := repo.UpsertLink(ctx, fork); !errors.Is(err, domain.ErrLineageConflict) {
		t.Fatalf("expected ErrLineageConflict on active fork, got %v", err)
	}

	// Chain B -> C.
	linkBC := domain.LineageLink{
		Provider:        "antigravity",
		CredentialKind:  domain.CredentialKindOAuthFile,
		OldAuthIndex:    "idx-B",
		OldFileName:     "acct.json",
		OldSourceAuthID: "acct.json",
		NewAuthIndex:    "idx-C",
		NewFileName:     "acct.json",
		NewSourceAuthID: "acct.json",
		ProvenanceKind:  domain.ProvenanceUpgradeVerified,
		CreatedAtMS:     2000,
		UpdatedAtMS:     2000,
	}
	if _, created, err := repo.UpsertLink(ctx, linkBC); err != nil || !created {
		t.Fatalf("UpsertLink(B->C) = (%v, %v)", created, err)
	}

	// Transitive cycle C -> A must fail closed.
	cycleCA := domain.LineageLink{
		Provider:        "antigravity",
		CredentialKind:  domain.CredentialKindOAuthFile,
		OldAuthIndex:    "idx-C",
		OldFileName:     "acct.json",
		OldSourceAuthID: "acct.json",
		NewAuthIndex:    "idx-A",
		NewFileName:     "acct.json",
		NewSourceAuthID: "acct.json",
		ProvenanceKind:  domain.ProvenanceOperatorConfirmed,
		CreatedAtMS:     2100,
		UpdatedAtMS:     2100,
	}
	if _, _, err := repo.UpsertLink(ctx, cycleCA); !errors.Is(err, domain.ErrLineageCycle) {
		t.Fatalf("expected ErrLineageCycle on C->A, got %v", err)
	}

	// ResolveAncestorsForTarget(C) returns B->C and A->B.
	ancestors, truncated, err := repo.ResolveAncestorsForTarget(ctx, "antigravity", "idx-C", "acct.json", "")
	if err != nil || truncated {
		t.Fatalf("ResolveAncestorsForTarget: %v", err)
	}
	if len(ancestors) != 2 || ancestors[0].OldAuthIndex != "idx-b" || ancestors[1].OldAuthIndex != "idx-a" {
		t.Fatalf("unexpected ancestors for idx-C: %+v", ancestors)
	}

	// Revoke A->B, verify idempotent re-revoke, verify C->A is now acyclic and allowed, then revoke C->A and reactivate A->B!
	revoked, err := repo.RevokeLink(ctx, savedAB.LineageKey, "operator_revoked", 3000)
	if err != nil {
		t.Fatalf("RevokeLink: %v", err)
	}
	if revoked.Status != domain.LinkStatusRevoked || revoked.RevokedAtMS == nil || *revoked.RevokedAtMS != 3000 {
		t.Fatalf("unexpected revoked link: %+v", revoked)
	}
	revokedAgain, err := repo.RevokeLink(ctx, savedAB.LineageKey, "manual_unlink", 4000)
	if err != nil || *revokedAgain.RevokedAtMS != 3000 {
		t.Fatalf("expected idempotent revoke keeping first timestamp, got (%+v, %v)", revokedAgain, err)
	}
	if _, err := repo.RevokeLink(ctx, "missing-key", "nope", 4000); !errors.Is(err, domain.ErrLineageNotFound) {
		t.Fatalf("expected ErrLineageNotFound, got %v", err)
	}

	// With A->B revoked, ResolveAncestorsForTarget(C) only yields B->C.
	ancestorsAfterRevoke, truncated, err := repo.ResolveAncestorsForTarget(ctx, "antigravity", "idx-C", "acct.json", "")
	if err != nil || truncated {
		t.Fatalf("ResolveAncestorsForTarget after revoke: %v", err)
	}
	if len(ancestorsAfterRevoke) != 1 || ancestorsAfterRevoke[0].OldAuthIndex != "idx-b" {
		t.Fatalf("unexpected ancestors after revoke: %+v", ancestorsAfterRevoke)
	}

	// Verification retries must not undo the revocation.
	if preserved, created, err := repo.UpsertLink(ctx, retryAB); err != nil || created || !reflect.DeepEqual(preserved, revoked) {
		t.Fatalf("automatic retry changed revocation: %+v (created=%v err=%v)", preserved, created, err)
	}
	// Only explicit confirmation may reactivate the same edge.
	reactivated, created, err := repo.UpsertLink(ctx, linkAB)
	if err != nil || !created {
		t.Fatalf("reactivate UpsertLink(A->B) = (%+v, %v, %v), want created=true", reactivated, created, err)
	}
	if reactivated.Status != domain.LinkStatusActive || reactivated.RevokedAtMS != nil || reactivated.RevokeReason != "" {
		t.Fatalf("reactivated link still has revocation metadata: %+v", reactivated)
	}

	// ListLinks filter coverage.
	activeLinks, err := repo.ListLinks(ctx, domain.ListFilter{
		Provider: "antigravity",
		Status:   domain.LinkStatusActive,
		FileName: "acct.json",
	})
	if err != nil || len(activeLinks) != 2 {
		t.Fatalf("ListLinks(active) = (%d items, %v), want 2", len(activeLinks), err)
	}
}

func TestInspectDiscoveryFactsHandlesMalformedRawJSON(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	repo := credentiallineage.New(db)

	if _, err := db.Exec(`
		insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
		values ('cred-1', 1, 'active', 100, 100);
		insert into gateway_credential_source_bindings (
			credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name,
			account_snapshot, account_id_snapshot, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms
		) values (
			'cred-1', 'runtime-v2', 'ag-alice.json', 'new-idx-1', 'antigravity', 'ag-alice.json',
			'alice@example.com', '', 'gen-v2', 1000, 2000
		);
	`); err != nil {
		t.Fatalf("seed gateway binding: %v", err)
	}

	if _, err := db.Exec(`
		insert into usage_events (
			event_hash, timestamp_ms, timestamp, created_at_ms, provider, model, auth_index,
			auth_provider_snapshot, auth_file_snapshot, account_snapshot, raw_json
		) values
		('eh-1', 100, '2026-12-20T00:00:00Z', 100, 'antigravity', 'claude-sonnet', 'old-idx-1', 'antigravity', 'ag-alice.json', 'alice@example.com', '{"auth_id":"ag-alice.json"}'),
		('eh-2', 200, '2026-12-20T00:00:01Z', 200, 'antigravity', 'claude-sonnet', 'old-idx-1', '', 'ag-alice.json', 'alice@example.com', '{not-valid-json'),
		('eh-3', 300, '2026-12-20T00:00:02Z', 300, 'antigravity', 'claude-sonnet', 'old-idx-1', 'antigravity', 'ag-alice.json', 'alice@example.com', '');
	`); err != nil {
		t.Fatalf("seed usage_events: %v", err)
	}

	snapshot, err := repo.InspectDiscoveryFacts(ctx, "ANTIGRAVITY", "ag-alice.json")
	if err != nil {
		t.Fatalf("InspectDiscoveryFacts: %v", err)
	}
	if !snapshot.LineageTablePresent || len(snapshot.ActiveBindings) != 1 || snapshot.ActiveBindings[0].AuthIndex != "new-idx-1" {
		t.Fatalf("unexpected active bindings: %+v", snapshot.ActiveBindings)
	}
	if len(snapshot.UsageGroups) != 1 {
		t.Fatalf("len(UsageGroups) = %d, want 1", len(snapshot.UsageGroups))
	}
	grp := snapshot.UsageGroups[0]
	if grp.EventCount != 3 || grp.MalformedRawJSONCount != 1 || grp.MinTimestampMS != 100 || grp.MaxTimestampMS != 300 {
		t.Fatalf("unexpected usage group aggregate: %+v", grp)
	}
	if len(grp.RawAuthIDs) != 1 || grp.RawAuthIDs[0] != "ag-alice.json" {
		t.Fatalf("unexpected RawAuthIDs: %+v", grp.RawAuthIDs)
	}
}

func TestPersistReconcileBatchTransaction(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	repo := credentiallineage.New(db)
	cap := domain.InventoryCapture{CaptureID: "src-inv-100-000000000001", UpgradeOperationID: 5, CapturedAtMS: 100, Items: []domain.InventoryObservation{
		{Provider: "Codex", AuthIndex: "A", PhysicalName: "Team.json"},
	}}
	first := testEdge("A", "B", "Team.json", "Member")
	fork := testEdge("A", "Z", "Team.json", "Member")
	cycle := testEdge("B", "A", "Team.json", "Member")
	last := testEdge("C", "D", "Team.json", "Member")
	if _, err := db.Exec(`create trigger test_fail_late before insert on upgrade_credential_lineage_links
		when new.old_auth_index = 'c' begin select raise(abort, 'injected write failure'); end`); err != nil {
		t.Fatal(err)
	}
	if result, err := repo.PersistReconcileBatch(ctx, &cap, []domain.LineageLink{first, fork, last}); err == nil || result.CreatedCount != 0 || len(result.ConflictLinks) != 0 {
		t.Fatalf("expected entire batch to fail: %+v (%v)", result, err)
	}
	for _, table := range []string{"upgrade_source_credential_captures", "upgrade_source_credential_inventory", "upgrade_credential_lineage_links"} {
		var n int
		if err := db.QueryRow("select count(*) from " + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("atomic rollback left %d rows in %s: %v", n, table, err)
		}
	}
	if _, err := db.Exec("drop trigger test_fail_late"); err != nil {
		t.Fatal(err)
	}
	result, err := repo.PersistReconcileBatch(ctx, &cap, []domain.LineageLink{first, fork, cycle, last})
	if err != nil || result.CreatedCount != 2 || len(result.Links) != 2 || len(result.ConflictLinks) != 2 ||
		!errors.Is(result.ConflictLinks[0].Err, domain.ErrLineageConflict) || !errors.Is(result.ConflictLinks[1].Err, domain.ErrLineageCycle) {
		t.Fatalf("unexpected partial conflict result: %+v (%v)", result, err)
	}
	if _, err := repo.RevokeLink(ctx, first.ComputeLineageKey(), "operator_revoked", 500); err != nil {
		t.Fatal(err)
	}
	result, err = repo.PersistReconcileBatch(ctx, &cap, []domain.LineageLink{first, last})
	if err != nil || result.PreservedRevokedCount != 1 || result.UpdatedCount != 1 || len(result.Links) != 1 {
		t.Fatalf("unexpected replay result: %+v (%v)", result, err)
	}
	latest, err := repo.LatestSourceInventoryCapture(ctx, 5)
	if err != nil || latest == nil || latest.CaptureID != cap.CaptureID || len(latest.Items) != 1 || latest.Items[0].AuthIndex != "a" {
		t.Fatalf("batch capture not persisted: %+v (%v)", latest, err)
	}
	empty := domain.InventoryCapture{CaptureID: "src-inv-100-000000000002", UpgradeOperationID: 5, CapturedAtMS: cap.CapturedAtMS}
	if err := repo.SaveSourceInventoryCapture(ctx, empty); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveSourceInventoryCapture(ctx, empty); err != nil {
		t.Fatalf("empty capture replay: %v", err)
	}
	latest, err = repo.LatestSourceInventoryCapture(ctx, 5)
	if err != nil || latest == nil || latest.CaptureID != empty.CaptureID || len(latest.Items) != 0 {
		t.Fatalf("latest empty capture = %+v (%v)", latest, err)
	}
	empty.CapturedAtMS++
	if err := repo.SaveSourceInventoryCapture(ctx, empty); !errors.Is(err, domain.ErrLineageConflict) {
		t.Fatalf("conflicting empty capture: %v", err)
	}
}

func testEdge(oldIndex, newIndex, fileName, member string) domain.LineageLink {
	return domain.LineageLink{
		Provider: "Codex", CredentialKind: domain.CredentialKindOAuthFile, ProvenanceKind: domain.ProvenanceUpgradeVerified,
		OldAuthIndex: oldIndex, NewAuthIndex: newIndex, OldFileName: fileName, NewFileName: fileName, MemberDiscriminator: member,
	}
}

func TestResolveAncestorsMemberAndExactFile(t *testing.T) {
	ctx := context.Background()
	repo := credentiallineage.New(openTestDB(t))
	add := func(link domain.LineageLink) {
		t.Helper()
		if _, created, err := repo.UpsertLink(ctx, link); err != nil || !created {
			t.Fatalf("add edge %+v: created=%v, %v", link, created, err)
		}
	}
	add(testEdge("A", "B", "Team.json", "Member"))
	add(testEdge("B", "C", "Team.json", "Member"))
	add(testEdge("A", "B", "Team.json", "member"))
	add(testEdge("E", "B", "Team.json", ""))
	add(testEdge("A", "C", "team.json", "Member"))
	for _, member := range []string{"", "Member"} {
		got, truncated, err := repo.ResolveAncestorsForTarget(ctx, "CODEX", "C", "Team.json", member)
		if err != nil || truncated || len(got) != 2 || got[0].OldAuthIndex != "b" || got[1].OldAuthIndex != "a" || got[1].MemberDiscriminator != "Member" {
			t.Fatalf("member %q returned %+v, truncated=%v, err=%v", member, got, truncated, err)
		}
	}
	checkAmbiguous := func(index string) {
		t.Helper()
		got, truncated, err := repo.ResolveAncestorsForTarget(ctx, "codex", index, "Team.json", "")
		if got != nil || truncated || !errors.Is(err, domain.ErrLineageAmbiguous) {
			t.Fatalf("ambiguous target %q: %+v %v %v", index, got, truncated, err)
		}
	}
	add(testEdge("D", "C", "Team.json", ""))
	checkAmbiguous("C") // empty and non-empty
	if _, err := repo.RevokeLink(ctx, testEdge("E", "B", "Team.json", "").ComputeLineageKey(), "manual_unlink", 100); err != nil {
		t.Fatal(err)
	}
	checkAmbiguous("B") // exact-case member labels are distinct
	if got, truncated, err := repo.ResolveAncestorsForTarget(ctx, "codex", "C", "team.json", "Member"); err != nil || truncated || len(got) != 1 || got[0].OldFileName != "team.json" {
		t.Fatalf("case-distinct file resolved incorrectly: %+v %v %v", got, truncated, err)
	}
}

func TestResolveAncestorsDepthLimit(t *testing.T) {
	ctx := context.Background()
	repo := credentiallineage.New(openTestDB(t))
	var links []domain.LineageLink
	for i := range 17 {
		links = append(links, testEdge(fmt.Sprint(i), fmt.Sprint(i+1), "team.json", "Member"))
	}
	if _, err := repo.PersistReconcileBatch(ctx, nil, links); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		index     string
		truncated bool
	}{{"16", false}, {"17", true}} {
		got, truncated, err := repo.ResolveAncestorsForTarget(ctx, "codex", test.index, "team.json", "Member")
		if err != nil || len(got) != 16 || truncated != test.truncated {
			t.Fatalf("ancestors of %s: %d, %v (%v)", test.index, len(got), truncated, err)
		}
	}
}

func TestImmediateWriteRespectsCanceledLockWait(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	db.SetMaxOpenConns(2)
	repo := credentiallineage.New(db)
	writer, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.ExecContext(ctx, "begin immediate"); err != nil {
		t.Fatal(err)
	}
	defer writer.ExecContext(ctx, "rollback")
	deadline, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	edge := testEdge("old", "new", "Team.json", "")
	if _, _, err := repo.UpsertLink(deadline, edge); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("contended write should stop at context deadline: %v", err)
	}
	var timeout int
	if err := db.QueryRow("pragma busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		t.Fatalf("pooled connection busy timeout = %d (%v)", timeout, err)
	}
	if _, err := writer.ExecContext(ctx, "rollback"); err != nil {
		t.Fatal(err)
	}
	if _, created, err := repo.UpsertLink(ctx, edge); err != nil || !created {
		t.Fatalf("connection could not write after lock released: created=%v (%v)", created, err)
	}
}

func TestRejectsUnsafeLineageWrites(t *testing.T) {
	ctx := context.Background()
	repo := credentiallineage.New(openTestDB(t))
	capture := domain.InventoryCapture{CaptureID: "src-inv-10-000000000001", UpgradeOperationID: 1, CapturedAtMS: 10,
		Items: []domain.InventoryObservation{{Provider: "codex", AuthIndex: "old", PhysicalName: "file.json", AccountSnapshot: "Team display label"}}}
	if err := repo.SaveSourceInventoryCapture(ctx, capture); !errors.Is(err, domain.ErrInvalidLineage) {
		t.Fatalf("unsafe capture result: %v", err)
	}
	if latest, err := repo.LatestSourceInventoryCapture(ctx, 1); err != nil || latest != nil {
		t.Fatalf("unsafe capture left rows: %v", err)
	}
	link := domain.LineageLink{Provider: "codex", CredentialKind: domain.CredentialKindOAuthFile, OldFileName: "file.json", NewFileName: "file.json",
		OldAuthIndex: "old", NewAuthIndex: "new", ProvenanceKind: domain.ProvenanceOperatorConfirmed}
	unsafe := link
	unsafe.EvidenceSummary = "mode=operator_confirmed;reason_code=context:ghp_example"
	if _, _, err := repo.UpsertLink(ctx, unsafe); !errors.Is(err, domain.ErrInvalidLineage) {
		t.Fatalf("unsafe evidence result: %v", err)
	}
	unsafe = link
	unsafe.RevokeReason = "note: cpa_example"
	if _, _, err := repo.UpsertLink(ctx, unsafe); !errors.Is(err, domain.ErrInvalidLineage) {
		t.Fatalf("unsafe reason on active link: %v", err)
	}
	saved, created, err := repo.UpsertLink(ctx, link)
	if err != nil || !created {
		t.Fatalf("refused writes left a link: %v", err)
	}
	for _, reason := range []string{"operator: cpa_example", "operator; ghp_example", "https://example.test", "code=operator", "regular prose"} {
		if _, err := repo.RevokeLink(ctx, saved.LineageKey, reason, 100); !errors.Is(err, domain.ErrInvalidLineage) {
			t.Fatalf("unsafe revoke result: %v", err)
		}
	}
	links, err := repo.ListLinks(ctx, domain.ListFilter{})
	if err != nil || len(links) != 1 || links[0].Status != domain.LinkStatusActive || links[0].RevokeReason != "" {
		t.Fatalf("invalid reason changed the link: %v", err)
	}
}
