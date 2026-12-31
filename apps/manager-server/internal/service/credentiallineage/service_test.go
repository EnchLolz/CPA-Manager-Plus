package credentiallineage_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	domain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	repository "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	service "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
)

func openServiceTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "service-lineage.sqlite"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func fixedClock(ms int64) func() time.Time {
	return func() time.Time {
		return time.UnixMilli(ms)
	}
}

func TestReconcileUpgradeLineage(t *testing.T) {
	ctx := context.Background()

	t.Run("missing source inventory skips gracefully", func(t *testing.T) {
		svc := service.New(repository.New(openServiceTestDB(t)), fixedClock(5000))
		report, err := svc.ReconcileUpgradeLineage(ctx, domain.ReconcileUpgradeRequest{
			UpgradeOperationID: 1,
			SourceCaptureID:    "",
			SourceInventory:    nil,
		})
		if err != nil {
			t.Fatalf("ReconcileUpgradeLineage: %v", err)
		}
		if report.Status != "skipped_no_source_inventory" || len(report.Links) != 0 || report.CreatedCount != 0 {
			t.Fatalf("unexpected report: %+v", report)
		}
	})

	t.Run("docker vs host path migration, nested fail-closed, plugin_virtual, identity mismatch, idempotent retry", func(t *testing.T) {
		svc := service.New(repository.New(openServiceTestDB(t)), fixedClock(10000))

		req := domain.ReconcileUpgradeRequest{
			UpgradeOperationID:           1,
			UpgradeAttempt:               "upg-attempt-1",
			DestinationRuntimeGeneration: "gen-v2-1",
			SourceCaptureID:              "src-inv-20-000000000001",
			SourceInventory: []domain.InventoryObservation{
				// 1. Regular OAuth file whose auth_index changed from container /root/.cli-proxy-api/ to host /data/runtime/.../auth/
				{
					SourceAuthID:      "codex-tom.json",
					AuthIndex:         "old-docker-codex-idx",
					Provider:          "codex",
					PhysicalName:      "codex-tom.json",
					AccountSnapshot:   "tom@example.com",
					AccountIDSnapshot: "ws-tom-1",
					CredentialKind:    domain.CredentialKindOAuthFile,
				},
				// 2. Same auth_index (unchanged), should count UnchangedCount and create no link.
				{
					SourceAuthID:      "gemini-same.json",
					AuthIndex:         "same-gemini-idx",
					Provider:          "gemini",
					PhysicalName:      "gemini-same.json",
					AccountSnapshot:   "same@example.com",
					ProjectIDSnapshot: "proj-same",
					CredentialKind:    domain.CredentialKindOAuthFile,
				},
				// 3. Nested subdirectory file team-a/shared.json MUST fail closed!
				{
					SourceAuthID:    "team-a/shared.json",
					AuthIndex:       "old-nested-idx",
					Provider:        "antigravity",
					PhysicalName:    "shared.json",
					AccountSnapshot: "nested@example.com",
					CredentialKind:  domain.CredentialKindOAuthFile,
				},
				// 4. Flat top-level shared.json cannot be verified alongside a nested sibling.
				{
					SourceAuthID:    "shared.json",
					AuthIndex:       "old-flat-idx",
					Provider:        "antigravity",
					PhysicalName:    "shared.json",
					AccountSnapshot: "flat@example.com",
					CredentialKind:  domain.CredentialKindOAuthFile,
				},
				// 5. Unambiguous plugin_virtual siblings sharing multi.json.
				{
					SourceAuthID:        "virtual-1",
					AuthIndex:           "old-virt-1",
					Provider:            "claude",
					PhysicalName:        "multi.json",
					AccountSnapshot:     "v1@example.com",
					ProjectIDSnapshot:   "proj-pool",
					MemberDiscriminator: "id:virtual-1|member:v1@example.com",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				{
					SourceAuthID:        "virtual-2",
					AuthIndex:           "old-virt-2",
					Provider:            "claude",
					PhysicalName:        "multi.json",
					AccountSnapshot:     "v2@example.com",
					ProjectIDSnapshot:   "proj-pool",
					MemberDiscriminator: "id:virtual-2|member:v2@example.com",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				// 6. Ambiguous plugin_virtual siblings (one missing MemberDiscriminator) MUST fail closed!
				{
					SourceAuthID:        "ambig-plugin.json",
					AuthIndex:           "old-ambig-1",
					Provider:            "antigravity",
					PhysicalName:        "ambig-plugin.json",
					MemberDiscriminator: "",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				{
					SourceAuthID:        "ambig-2",
					AuthIndex:           "old-ambig-2",
					Provider:            "antigravity",
					PhysicalName:        "ambig-plugin.json",
					MemberDiscriminator: "id:ambig-2",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				// 7. Identity mismatch on destination (different workspace/account_id) MUST fail closed!
				{
					SourceAuthID:      "codex-mismatch.json",
					AuthIndex:         "old-mismatch-idx",
					Provider:          "codex",
					PhysicalName:      "codex-mismatch.json",
					AccountSnapshot:   "alice@example.com",
					AccountIDSnapshot: "ws-alice",
					CredentialKind:    domain.CredentialKindOAuthFile,
				},
				// 8. Missing receipt MUST fail closed!
				{
					SourceAuthID:    "no-receipt.json",
					AuthIndex:       "old-noreceipt-idx",
					Provider:        "antigravity",
					PhysicalName:    "no-receipt.json",
					AccountSnapshot: "nr@example.com",
					CredentialKind:  domain.CredentialKindOAuthFile,
				},
			},
			SettledReceipts: []domain.SettledImportReceipt{
				{FileName: "codex-tom.json", Provider: "codex", Outcome: "migrated", SourceSHA256: "sha-tom", ExpectedProvider: "codex", ExpectedEmail: "tom@example.com", ExpectedAccountID: "ws-tom-1"},
				{FileName: "gemini-same.json", Provider: "gemini", Outcome: "migrated", SourceSHA256: "sha-gem", ExpectedProvider: "gemini", ExpectedProjectID: "proj-same"},
				{FileName: "shared.json", Provider: "antigravity", Outcome: "migrated", SourceSHA256: "sha-shared", ExpectedProvider: "antigravity", ExpectedEmail: "flat@example.com"},
				{FileName: "multi.json", Provider: "claude", Outcome: "migrated", SourceSHA256: "sha-multi", ExpectedProvider: "claude", ExpectedProjectID: "proj-pool"},
				{FileName: "ambig-plugin.json", Provider: "antigravity", Outcome: "migrated", SourceSHA256: "sha-ambig"},
				{FileName: "codex-mismatch.json", Provider: "codex", Outcome: "migrated", SourceSHA256: "sha-mm"},
			},
			DestinationInventory: []domain.InventoryObservation{
				{
					SourceAuthID:      "codex-tom.json",
					AuthIndex:         "new-host-codex-idx",
					Provider:          "codex",
					PhysicalName:      "codex-tom.json",
					AccountSnapshot:   "TOM@EXAMPLE.COM",
					AccountIDSnapshot: "ws-tom-1",
					CredentialKind:    domain.CredentialKindOAuthFile,
				},
				{
					SourceAuthID:      "gemini-same.json",
					AuthIndex:         "same-gemini-idx",
					Provider:          "gemini",
					PhysicalName:      "gemini-same.json",
					AccountSnapshot:   "same@example.com",
					ProjectIDSnapshot: "proj-same",
					CredentialKind:    domain.CredentialKindOAuthFile,
				},
				{
					SourceAuthID:    "shared.json",
					AuthIndex:       "new-flat-idx",
					Provider:        "antigravity",
					PhysicalName:    "shared.json",
					AccountSnapshot: "flat@example.com",
					CredentialKind:  domain.CredentialKindOAuthFile,
				},
				{
					SourceAuthID:        "virtual-1",
					AuthIndex:           "new-virt-1",
					Provider:            "claude",
					PhysicalName:        "multi.json",
					AccountSnapshot:     "v1@example.com",
					ProjectIDSnapshot:   "proj-pool",
					MemberDiscriminator: "id:virtual-1|member:v1@example.com",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				{
					SourceAuthID:        "virtual-2",
					AuthIndex:           "new-virt-2",
					Provider:            "claude",
					PhysicalName:        "multi.json",
					AccountSnapshot:     "v2@example.com",
					ProjectIDSnapshot:   "proj-pool",
					MemberDiscriminator: "id:virtual-2|member:v2@example.com",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				{
					SourceAuthID:        "ambig-plugin.json",
					AuthIndex:           "new-ambig-1",
					Provider:            "antigravity",
					PhysicalName:        "ambig-plugin.json",
					MemberDiscriminator: "",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				{
					SourceAuthID:        "ambig-2",
					AuthIndex:           "new-ambig-2",
					Provider:            "antigravity",
					PhysicalName:        "ambig-plugin.json",
					MemberDiscriminator: "id:ambig-2",
					CredentialKind:      domain.CredentialKindPluginVirtual,
					RuntimeOnly:         true,
				},
				{
					SourceAuthID:      "codex-mismatch.json",
					AuthIndex:         "new-mismatch-idx",
					Provider:          "codex",
					PhysicalName:      "codex-mismatch.json",
					AccountSnapshot:   "bob@example.com",
					AccountIDSnapshot: "ws-bob",
					CredentialKind:    domain.CredentialKindOAuthFile,
				},
				{
					SourceAuthID:    "no-receipt.json",
					AuthIndex:       "new-noreceipt-idx",
					Provider:        "antigravity",
					PhysicalName:    "no-receipt.json",
					AccountSnapshot: "nr@example.com",
					CredentialKind:  domain.CredentialKindOAuthFile,
				},
			},
		}
		for i := range req.SettledReceipts {
			r := &req.SettledReceipts[i]
			r.SourceSHA256, r.ExpectedFileSizeBytes, r.ExpectedFileModTimeMS = strings.Repeat("a", 64), 40, 15
		}
		for _, group := range [][]domain.InventoryObservation{req.SourceInventory, req.DestinationInventory} {
			for i := range group {
				group[i].FileSizeBytes, group[i].FileModTimeMS, group[i].CapturedAtMS = 40, 15, 20
				if group[i].CredentialKind == domain.CredentialKindOAuthFile {
					group[i].FileBackedProven = true
				} else {
					group[i].BackingSourceName = group[i].PhysicalName
				}
			}
		}

		report, err := svc.ReconcileUpgradeLineage(ctx, req)
		if err != nil {
			t.Fatalf("ReconcileUpgradeLineage: %v", err)
		}
		if report.Status != "reconciled_with_unresolved" {
			t.Fatalf("Status = %q, want reconciled_with_unresolved", report.Status)
		}
		// Created links: codex-tom.json, virtual-1, virtual-2 = 3.
		if report.CreatedCount != 3 || report.UpdatedCount != 0 || report.UnchangedCount != 1 {
			t.Fatalf("counts = (created=%d, updated=%d, unchanged=%d), want (3, 0, 1)", report.CreatedCount, report.UpdatedCount, report.UnchangedCount)
		}

		reasonsByFile := make(map[string][]string)
		for _, u := range report.Unresolved {
			reasonsByFile[u.FileName] = append(reasonsByFile[u.FileName], u.Reason)
		}
		if !slices.Equal(reasonsByFile["shared.json"], []string{"source_ambiguous", "source_ambiguous"}) {
			t.Fatalf("expected both shared.json observations to be ambiguous, got %+v", report.Unresolved)
		}
		if !slices.Contains(reasonsByFile["ambig-plugin.json"], "plugin_virtual_member_ambiguous") {
			t.Fatalf("expected plugin_virtual_member_ambiguous, got %+v", report.Unresolved)
		}
		if !slices.Contains(reasonsByFile["codex-mismatch.json"], "identity_mismatch") {
			t.Fatalf("expected identity_mismatch, got %+v", report.Unresolved)
		}
		if !slices.Contains(reasonsByFile["no-receipt.json"], "source_receipt_missing") {
			t.Fatalf("expected source_receipt_missing, got %+v", report.Unresolved)
		}

		// Idempotent retry updates existing links cleanly without duplicating.
		retryReport, err := svc.ReconcileUpgradeLineage(ctx, req)
		if err != nil {
			t.Fatalf("retry ReconcileUpgradeLineage: %v", err)
		}
		if retryReport.CreatedCount != 0 || retryReport.UpdatedCount != 3 || retryReport.UnchangedCount != 1 {
			t.Fatalf("retry counts = (created=%d, updated=%d, unchanged=%d), want (0, 3, 1)",
				retryReport.CreatedCount, retryReport.UpdatedCount, retryReport.UnchangedCount)
		}
	})
}

func TestDiscoverConfirmAndUnlinkOnSyntheticUpgradeFixture(t *testing.T) {
	ctx := context.Background()
	db := openServiceTestDB(t)
	repo := repository.New(db)
	svc := service.New(repo, fixedClock(9000000))

	// Seed synthetic UpgradeFixture-like identities, active v2 bindings, and historical/new usage_events.
	if _, err := db.Exec(`
		insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms) values
			('cred-alice', 1, 'active', 100, 100),
			('cred-bob', 1, 'active', 100, 100),
			('cred-tom', 1, 'active', 100, 100),
			('cred-wb', 1, 'active', 100, 100),
			('cred-virt', 1, 'active', 100, 100),
			('cred-repl', 1, 'active', 100, 100);

		insert into gateway_credential_source_bindings (
			credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name,
			account_snapshot, account_id_snapshot, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms
		) values
			('cred-alice', 'v2-rt', 'antigravity-alice@example.com.json', 'new-alice-idx', 'antigravity', 'antigravity-alice@example.com.json', 'alice@example.com', 'project-alpha', 'gen-v2', 5000000, 6000000),
			('cred-bob', 'v2-rt', 'ag-bob@example.com.json', 'new-bob-idx', 'antigravity', 'ag-bob@example.com.json', 'bob@example.com', '', 'gen-v2', 5000000, 5000000),
			('cred-tom', 'v2-rt', 'codex-tom.json', 'new-tom-idx', 'codex', 'codex-tom.json', 'tom@example.com', 'ws-tom-1', 'gen-v2', 5000000, 6000000),
			('cred-wb', 'v2-rt', 'wb-smile.json', 'new-wb-idx', 'workbuddy', 'wb-smile.json', 'DisplayA', '', 'gen-v2', 5000000, 6000000),
			('cred-virt', 'v2-rt', 'virtual-pool.json', 'new-virt-idx', 'antigravity', 'virtual-pool.json', 'v@example.com', '', 'gen-v2', 5000000, 6000000),
			('cred-repl', 'v2-rt', 'shared-account.json', 'new-repl-idx', 'antigravity', 'shared-account.json', 'newowner@example.com', '', 'gen-v2', 5000000, 6000000);
	`); err != nil {
		t.Fatalf("seed gateway bindings: %v", err)
	}

	if _, err := db.Exec(`
		insert into usage_events (
			event_hash, timestamp_ms, timestamp, created_at_ms, provider, model, auth_index,
			auth_provider_snapshot, auth_file_snapshot, account_snapshot, auth_account_id_snapshot, auth_project_id_snapshot, raw_json
		) values
			-- 1. Antigravity alice (split across old and new non-overlapping windows)
			('ev-upgrade-1', 1000000, '2026-11-04T00:00:00Z', 1000000, 'antigravity', 'claude-sonnet', 'old-alice-idx', 'antigravity', 'antigravity-alice@example.com.json', 'antigravity-alice@example.com.json', '', 'project-alpha', '{"auth_id":"antigravity-alice@example.com.json"}'),
			('ev-upgrade-2', 4000000, '2026-12-22T23:35:00Z', 4000000, 'antigravity', 'claude-sonnet', 'old-alice-idx', 'antigravity', 'antigravity-alice@example.com.json', 'alice@example.com', '', 'project-alpha', '{"auth_id":"antigravity-alice@example.com.json"}'),
			('ev-upgrade-3', 5000100, '2026-12-23T00:51:00Z', 5000100, 'antigravity', 'claude-sonnet', 'new-alice-idx', 'antigravity', 'antigravity-alice@example.com.json', 'alice@example.com', '', 'project-alpha', '{"auth_id":"antigravity-alice@example.com.json"}'),

			-- 2. Antigravity bob (new binding has 0 events yet; old.MaxTS < binding.FirstSeenAtMS)
			('ev-upgrade-4', 2000000, '2026-12-10T00:00:00Z', 2000000, 'antigravity', 'claude-sonnet', 'old-bob-idx', 'antigravity', 'ag-bob@example.com.json', 'bob@example.com', '', '', '{"auth_id":"ag-bob@example.com.json"}'),
			('ev-upgrade-5', 4999999, '2026-12-22T23:00:00Z', 4999999, 'antigravity', 'claude-sonnet', 'old-bob-idx', 'antigravity', 'ag-bob@example.com.json', 'bob@example.com', '', '', '{"auth_id":"ag-bob@example.com.json"}'),

			-- 3. Codex tom (workspace + normalized email match)
			('ev-upgrade-6', 1500000, '2026-12-01T00:00:00Z', 1500000, 'codex', 'gpt-5', 'old-tom-idx', 'codex', 'codex-tom.json', 'TOM@example.com', '', 'codex-account-id:v1:ws-tom-1', '{"auth_id":"codex-tom.json"}'),
			('ev-upgrade-7', 5100000, '2026-12-23T01:42:00Z', 5100000, 'codex', 'gpt-5', 'new-tom-idx', 'codex', 'codex-tom.json', 'tom@example.com', '', 'codex-account-id:v1:ws-tom-1', '{"auth_id":"codex-tom.json"}'),

			-- 4. WorkBuddy display nickname drift ('DisplayA [CN]' -> 'DisplayA') with matching auth_id and non-overlapping window
			('ev-upgrade-8', 1200000, '2026-12-01T00:00:00Z', 1200000, 'workbuddy', 'wb-model', 'old-wb-idx', 'workbuddy', 'wb-smile.json', 'DisplayA [CN]', '', '', '{"auth_id":"wb-smile.json"}'),
			('ev-upgrade-9', 5200000, '2026-12-23T02:00:00Z', 5200000, 'workbuddy', 'wb-model', 'new-wb-idx', 'workbuddy', 'wb-smile.json', 'DisplayA', '', '', '{"auth_id":"wb-smile.json"}'),

			-- 5. Concurrent overlapping virtual multi-auth on virtual-pool.json (MUST be rejected!)
			('ev-upgrade-10', 1000000, '2026-12-01T00:00:00Z', 1000000, 'antigravity', 'claude-sonnet', 'old-virt-a', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', ''),
			('ev-upgrade-11', 3000000, '2026-12-10T00:00:00Z', 3000000, 'antigravity', 'claude-sonnet', 'old-virt-a', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', ''),
			('ev-upgrade-12', 2000000, '2026-12-05T00:00:00Z', 2000000, 'antigravity', 'claude-sonnet', 'old-virt-b', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', ''),
			('ev-upgrade-13', 4000000, '2026-12-15T00:00:00Z', 4000000, 'antigravity', 'claude-sonnet', 'old-virt-b', 'antigravity', 'virtual-pool.json', 'v@example.com', '', '', ''),

			-- 6. Replaced email on same filename (MUST be rejected!)
			('ev-upgrade-14', 1000000, '2026-12-01T00:00:00Z', 1000000, 'antigravity', 'claude-sonnet', 'old-repl-idx', 'antigravity', 'shared-account.json', 'oldowner@example.com', '', '', '{"auth_id":"shared-account.json"}'),
			('ev-upgrade-15', 5300000, '2026-12-23T03:00:00Z', 5300000, 'antigravity', 'claude-sonnet', 'new-repl-idx', 'antigravity', 'shared-account.json', 'newowner@example.com', '', '', '{"auth_id":"shared-account.json"}');
	`); err != nil {
		t.Fatalf("seed usage_events: %v", err)
	}

	candidates, err := svc.Discover(ctx, domain.DiscoveryOptions{})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	byOldIdx := make(map[string]domain.DiscoveryCandidate, len(candidates))
	for _, c := range candidates {
		byOldIdx[c.OldAuthIndex] = c
	}

	// Verify high-confidence eligible candidates.
	for _, idx := range []string{"old-alice-idx", "old-bob-idx", "old-tom-idx"} {
		c, ok := byOldIdx[idx]
		if !ok {
			t.Fatalf("missing candidate %s", idx)
		}
		if !c.Eligible || c.Confidence != domain.ConfidenceHigh || len(c.BlockReasons) != 0 {
			t.Fatalf("candidate %s expected high-confidence eligible, got %+v", idx, c)
		}
	}
	if c := byOldIdx["old-alice-idx"]; c.ProjectIDSnapshot != "project-alpha" || c.AccountIDSnapshot != "" || c.AccountSnapshot != "alice@example.com" {
		t.Fatalf("UpgradeFixture filename fallback or project was not resolved correctly: %+v", c)
	}
	if c := byOldIdx["old-tom-idx"]; c.AccountIDSnapshot != "ws-tom-1" || c.ProjectIDSnapshot != "" {
		t.Fatalf("Codex legacy workspace marker yielded wrong snapshots: %+v", c)
	}

	// A shared filename does not prove that the display label belongs to the same account.
	wb, ok := byOldIdx["old-wb-idx"]
	if !ok || wb.Eligible || wb.Confidence != domain.ConfidenceNone || !slices.Contains(wb.BlockReasons, "insufficient_identity_evidence") {
		t.Fatalf("WorkBuddy candidate mismatch: %+v", wb)
	}

	// Verify concurrent overlapping virtual multi-auth rejected.
	for _, idx := range []string{"old-virt-a", "old-virt-b"} {
		c, ok := byOldIdx[idx]
		if !ok || c.Eligible || !slices.Contains(c.BlockReasons, "overlapping_historical_indexes") {
			t.Fatalf("virtual candidate %s expected overlapping_historical_indexes rejection, got %+v", idx, c)
		}
	}

	// Verify replaced-email same-filename rejected.
	repl, ok := byOldIdx["old-repl-idx"]
	if !ok || repl.Eligible || !slices.Contains(repl.BlockReasons, "email_mismatch") {
		t.Fatalf("replaced-email candidate expected email_mismatch rejection, got %+v", repl)
	}

	// ConfirmLink MUST reject ineligible candidate with ErrCandidateIneligible.
	if _, _, err := svc.ConfirmLink(ctx, domain.ConfirmLinkRequest{
		Provider:     "antigravity",
		OldAuthIndex: "old-repl-idx",
		OldFileName:  "shared-account.json",
		NewAuthIndex: "new-repl-idx",
		NewFileName:  "shared-account.json",
	}); !errors.Is(err, domain.ErrCandidateIneligible) {
		t.Fatalf("expected ErrCandidateIneligible for replaced-email ConfirmLink, got %v", err)
	}

	// Only the three candidates with shared identity can be confirmed.
	batchReport, err := svc.ConfirmAllEligible(ctx, domain.DiscoveryOptions{}, "high", "operator_confirmed")
	if err != nil {
		t.Fatalf("ConfirmAllEligible(high): %v", err)
	}
	if batchReport.ConfirmedCount != 3 || batchReport.EligibleCount != 3 {
		t.Fatalf("unexpected batch report: %+v", batchReport)
	}

	wbReq := domain.ConfirmLinkRequest{
		Provider:     "workbuddy",
		OldAuthIndex: "old-wb-idx",
		OldFileName:  "wb-smile.json",
		NewAuthIndex: "new-wb-idx",
		NewFileName:  "wb-smile.json",
		Reason:       "operator_confirmed",
	}
	if _, _, err := svc.ConfirmLink(ctx, wbReq); !errors.Is(err, domain.ErrCandidateIneligible) {
		t.Fatalf("expected display drift refusal, got %v", err)
	}
	if _, err := db.Exec("update usage_events set account_snapshot='DisplayA' where auth_index='old-wb-idx'"); err != nil {
		t.Fatal(err)
	}
	invalid := wbReq
	invalid.Reason = "operator context: cpa_example"
	if _, _, err := svc.ConfirmLink(ctx, invalid); !errors.Is(err, domain.ErrInvalidLineage) {
		t.Fatalf("expected confirmation reason refusal, got %v", err)
	}
	invalid = wbReq
	invalid.EvidenceSummary = "reason_code=context:ghp_example"
	if _, _, err := svc.ConfirmLink(ctx, invalid); !errors.Is(err, domain.ErrInvalidLineage) {
		t.Fatalf("expected confirmation evidence refusal, got %v", err)
	}
	if _, err := svc.ConfirmAllEligible(ctx, domain.DiscoveryOptions{}, "medium", "operator; ghp_example"); !errors.Is(err, domain.ErrInvalidLineage) {
		t.Fatalf("expected batch confirmation reason refusal, got %v", err)
	}
	wbLink, created, err := svc.ConfirmLink(ctx, wbReq)
	if err != nil || !created {
		t.Fatalf("ConfirmLink(workbuddy) = (%+v, %v, %v)", wbLink, created, err)
	}
	if !domain.ValidateEvidenceSummary(wbLink.EvidenceSummary) || !strings.Contains(wbLink.EvidenceSummary, "reason_code=operator_confirmed") {
		t.Fatalf("expected structured confirmation evidence: %+v", wbLink)
	}
	if wbLink.ProvenanceKind != domain.ProvenanceOperatorConfirmed || wbLink.ValidFromMS != 1200000 || wbLink.ValidUntilMS != 1200000 {
		t.Fatalf("unexpected WorkBuddy confirmed link: %+v", wbLink)
	}

	// Verify List & Unlink round-trip.
	activeLinks, err := svc.List(ctx, domain.ListFilter{Status: domain.LinkStatusActive})
	if err != nil || len(activeLinks) != 4 {
		t.Fatalf("List(active) = (%d items, %v), want 4", len(activeLinks), err)
	}

	revoked, err := svc.Unlink(ctx, wbLink.LineageKey, "operator_revoked")
	if err != nil || revoked.Status != domain.LinkStatusRevoked {
		t.Fatalf("Unlink = (%+v, %v)", revoked, err)
	}

	activeAfterUnlink, err := svc.List(ctx, domain.ListFilter{Status: domain.LinkStatusActive})
	if err != nil || len(activeAfterUnlink) != 3 {
		t.Fatalf("List(active after unlink) = (%d items, %v), want 3", len(activeAfterUnlink), err)
	}

	// After unlink, WorkBuddy appears eligible and not AlreadyLinked again in Discover.
	wbAfter, err := svc.Discover(ctx, domain.DiscoveryOptions{Provider: "workbuddy", FileName: "wb-smile.json"})
	if err != nil || len(wbAfter) != 1 || !wbAfter[0].Eligible || wbAfter[0].AlreadyLinked {
		t.Fatalf("unexpected WorkBuddy discovery after unlink: %+v (err=%v)", wbAfter, err)
	}
}

func TestDiscoverFailClosedGuards(t *testing.T) {
	ctx := context.Background()
	db := openServiceTestDB(t)
	svc := service.New(repository.New(db), fixedClock(9000000))

	if _, err := db.Exec(`
		insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms) values
			('cred-overlap', 1, 'active', 100, 100),
			('cred-codex-noid', 1, 'active', 100, 100),
			('cred-proj', 1, 'active', 100, 100),
			('cred-multi-1', 1, 'active', 100, 100),
			('cred-multi-2', 1, 'active', 100, 100);

		insert into gateway_credential_source_bindings (
			credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name,
			account_snapshot, account_id_snapshot, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms
		) values
			('cred-overlap', 'v2-rt', 'overlap.json', 'new-ov-idx', 'antigravity', 'overlap.json', 'ov@example.com', '', 'gen-v2', 2000, 4000),
			('cred-codex-noid', 'v2-rt', 'codex-noid.json', 'new-cn-idx', 'codex', 'codex-noid.json', 'user@example.com', '', 'gen-v2', 5000, 6000),
			('cred-proj', 'v2-rt', 'gem-proj.json', 'new-proj-idx', 'gemini', 'gem-proj.json', 'g@example.com', '', 'gen-v2', 5000, 6000),
			('cred-multi-1', 'v2-rt', 'm1', 'new-m1-idx', 'claude', 'shared-virt.json', 'm1@example.com', '', 'gen-v2', 5000, 6000),
			('cred-multi-2', 'v2-rt', 'm2', 'new-m2-idx', 'claude', 'shared-virt.json', 'm2@example.com', '', 'gen-v2', 5000, 6000);

		insert into usage_events (
			event_hash, timestamp_ms, timestamp, created_at_ms, provider, model, auth_index,
			auth_provider_snapshot, auth_file_snapshot, account_snapshot, auth_account_id_snapshot, auth_project_id_snapshot, raw_json
		) values
			-- Overlapping activity window: old max 2500 >= new min 2000
			('fc-1', 1000, '2026-12-01T00:00:00Z', 1000, 'antigravity', 'claude-sonnet', 'old-ov-idx', 'antigravity', 'overlap.json', 'ov@example.com', '', '', '{"auth_id":"overlap.json"}'),
			('fc-2', 2500, '2026-12-01T00:00:01Z', 2500, 'antigravity', 'claude-sonnet', 'old-ov-idx', 'antigravity', 'overlap.json', 'ov@example.com', '', '', '{"auth_id":"overlap.json"}'),
			('fc-3', 2000, '2026-12-01T00:00:02Z', 2000, 'antigravity', 'claude-sonnet', 'new-ov-idx', 'antigravity', 'overlap.json', 'ov@example.com', '', '', '{"auth_id":"overlap.json"}'),

			-- Codex missing account_id_snapshot
			('fc-4', 1000, '2026-12-01T00:00:00Z', 1000, 'codex', 'gpt-5', 'old-cn-idx', 'codex', 'codex-noid.json', 'user@example.com', '', '', '{"auth_id":"codex-noid.json"}'),
			('fc-5', 5100, '2026-12-02T00:00:00Z', 5100, 'codex', 'gpt-5', 'new-cn-idx', 'codex', 'codex-noid.json', 'user@example.com', '', '', '{"auth_id":"codex-noid.json"}'),

			-- Project ID mismatch + raw_json.auth_id mismatch
			('fc-6', 1000, '2026-12-01T00:00:00Z', 1000, 'gemini', 'gemini-2.5-pro', 'old-proj-idx', 'gemini', 'gem-proj.json', 'g@example.com', '', 'proj-old', '{"auth_id":"other.json"}'),
			('fc-7', 5100, '2026-12-02T00:00:00Z', 5100, 'gemini', 'gemini-2.5-pro', 'new-proj-idx', 'gemini', 'gem-proj.json', 'g@example.com', '', 'proj-new', '{"auth_id":"gem-proj.json"}'),

			-- Multiple active bindings sharing shared-virt.json
			('fc-8', 1000, '2026-12-01T00:00:00Z', 1000, 'claude', 'claude-sonnet', 'old-m-idx', 'claude', 'shared-virt.json', 'm1@example.com', '', '', '');
	`); err != nil {
		t.Fatalf("seed fail-closed fixture: %v", err)
	}

	candidates, err := svc.Discover(ctx, domain.DiscoveryOptions{})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	byOld := make(map[string]domain.DiscoveryCandidate)
	for _, c := range candidates {
		byOld[c.OldAuthIndex] = c
	}

	if c := byOld["old-ov-idx"]; c.Eligible || !slices.Contains(c.BlockReasons, "overlapping_activity_window") {
		t.Fatalf("expected overlapping_activity_window, got %+v", c)
	}
	if c := byOld["old-cn-idx"]; c.Eligible || !slices.Contains(c.BlockReasons, "codex_identity_unverified") {
		t.Fatalf("expected codex_identity_unverified, got %+v", c)
	}
	if c := byOld["old-proj-idx"]; c.Eligible ||
		!slices.Contains(c.BlockReasons, "project_id_mismatch") ||
		!slices.Contains(c.BlockReasons, "source_auth_id_mismatch") {
		t.Fatalf("expected project_id_mismatch and source_auth_id_mismatch, got %+v", c)
	}
	if c := byOld["old-m-idx"]; c.Eligible || !slices.Contains(c.BlockReasons, "multiple_active_bindings") {
		t.Fatalf("expected multiple_active_bindings, got %+v", c)
	}
}

func TestReconcileRequiresVerifiedEvidence(t *testing.T) {
	for _, tt := range []struct {
		name   string
		want   string
		modify func(*domain.ReconcileUpgradeRequest)
	}{
		{"exact receipt filename", "source_receipt_missing", func(r *domain.ReconcileUpgradeRequest) { r.SettledReceipts[0].FileName = "team.json" }},
		{"blank receipt digest", "source_receipt_unverified", func(r *domain.ReconcileUpgradeRequest) { r.SettledReceipts[0].SourceSHA256 = " \t" }},
		{"missing source file proof", "copied_source_identity_unverified", func(r *domain.ReconcileUpgradeRequest) { r.SourceInventory[0].FileBackedProven = false }},
		{"missing source modtime", "copied_source_identity_unverified", func(r *domain.ReconcileUpgradeRequest) { r.SourceInventory[0].FileModTimeMS = 0 }},
		{"missing receipt modtime", "copied_source_identity_unverified", func(r *domain.ReconcileUpgradeRequest) { r.SettledReceipts[0].ExpectedFileModTimeMS = 0 }},
		{"missing source size", "copied_source_identity_unverified", func(r *domain.ReconcileUpgradeRequest) { r.SourceInventory[0].FileSizeBytes = 0 }},
		{"missing receipt size", "copied_source_identity_unverified", func(r *domain.ReconcileUpgradeRequest) { r.SettledReceipts[0].ExpectedFileSizeBytes = 0 }},
		{"wrong source size", "copied_source_identity_unverified", func(r *domain.ReconcileUpgradeRequest) { r.SettledReceipts[0].ExpectedFileSizeBytes++ }},
		{"blocked source", "sibling_observation_unverifiable", func(r *domain.ReconcileUpgradeRequest) {
			r.BlockedSourceFiles = map[string]string{"codex\x00Team.json": "invalid"}
		}},
		{"blocked destination", "sibling_observation_unverifiable", func(r *domain.ReconcileUpgradeRequest) {
			r.BlockedDestinationFiles = map[string]string{"codex\x00Team.json": "invalid"}
		}},
		{"nested destination sibling", "destination_ambiguous", func(r *domain.ReconcileUpgradeRequest) {
			sibling := r.DestinationInventory[0]
			sibling.SourceAuthID, sibling.AuthIndex = "nested/Team.json", "sibling"
			r.DestinationInventory = append(r.DestinationInventory, sibling)
		}},
		{"case distinct sibling", "", func(r *domain.ReconcileUpgradeRequest) {
			r.BlockedSourceFiles = map[string]string{"codex\x00team.json": "invalid"}
		}},
		{"both workspaces missing", "identity_mismatch", func(r *domain.ReconcileUpgradeRequest) {
			r.SourceInventory[0].AccountIDSnapshot, r.DestinationInventory[0].AccountIDSnapshot = "", ""
		}},
		{"both members missing", "identity_mismatch", func(r *domain.ReconcileUpgradeRequest) {
			r.SourceInventory[0].AccountSnapshot, r.DestinationInventory[0].AccountSnapshot = "", ""
		}},
		{"filename is not Codex email", "identity_mismatch", func(r *domain.ReconcileUpgradeRequest) {
			r.SourceInventory[0].AccountSnapshot = "codex-user@example.com.json"
		}},
		{"case distinct workspace", "identity_mismatch", func(r *domain.ReconcileUpgradeRequest) { r.DestinationInventory[0].AccountIDSnapshot = "WS" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			svc := service.New(repository.New(openServiceTestDB(t)), fixedClock(500))
			src := domain.InventoryObservation{Provider: "codex", PhysicalName: "Team.json", SourceAuthID: "Team.json", AuthIndex: "OLD", AccountSnapshot: "User@example.com", AccountIDSnapshot: "ws"}
			src.FileBackedProven = true
			src.FileSizeBytes, src.FileModTimeMS, src.CapturedAtMS = 40, 15, 20
			dst := src
			dst.AuthIndex = "NEW"
			req := domain.ReconcileUpgradeRequest{
				SourceInventory: []domain.InventoryObservation{src}, DestinationInventory: []domain.InventoryObservation{dst},
				SettledReceipts: []domain.SettledImportReceipt{{FileName: "Team.json", Provider: "codex", Outcome: "migrated", SourceSHA256: strings.Repeat("a", 64), ExpectedProvider: "codex", ExpectedEmail: "user@example.com", ExpectedAccountID: "ws", ExpectedFileModTimeMS: 15, ExpectedFileSizeBytes: 40}},
			}
			tt.modify(&req)
			report, err := svc.ReconcileUpgradeLineage(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if report.CreatedCount != 1 || report.UnresolvedCount != 0 {
					t.Fatalf("expected exact-case unaffected link: %+v", report)
				}
			} else if report.CreatedCount != 0 || len(report.Unresolved) != 1 || report.Unresolved[0].Reason != tt.want {
				t.Fatalf("wanted unresolved reason %q, got %+v", tt.want, report)
			}
		})
	}
}

func TestReconcileVirtualRequiresCopiedVersionAndIdentity(t *testing.T) {
	for _, tc := range []struct {
		name  string
		size  int64
		mtime int64
		email string
	}{
		{"missing size", 0, 15, "user@example.com"},
		{"wrong size", 41, 15, "user@example.com"},
		{"missing modtime", 40, 0, "user@example.com"},
		{"wrong modtime", 40, 16, "user@example.com"},
		{"wrong receipt identity", 40, 15, "other@example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := service.New(repository.New(openServiceTestDB(t)), fixedClock(500))
			src := domain.InventoryObservation{
				Provider: "antigravity", CredentialKind: domain.CredentialKindPluginVirtual, SourceAuthID: "child",
				AuthIndex: "old", PhysicalName: "child.json", BackingSourceName: "team.json", AccountSnapshot: "user@example.com",
				MemberDiscriminator: "id:child", CapturedAtMS: 20, FileSizeBytes: 40, FileModTimeMS: 15,
			}
			dst := src
			dst.AuthIndex = "new"
			receipt := domain.SettledImportReceipt{
				FileName: "team.json", Outcome: "migrated", SourceSHA256: strings.Repeat("a", 64), ExpectedProvider: "antigravity",
				ExpectedEmail: tc.email, ExpectedFileSizeBytes: tc.size, ExpectedFileModTimeMS: tc.mtime,
			}
			report, err := svc.ReconcileUpgradeLineage(context.Background(), domain.ReconcileUpgradeRequest{
				SourceInventory: []domain.InventoryObservation{src}, DestinationInventory: []domain.InventoryObservation{dst},
				SettledReceipts: []domain.SettledImportReceipt{receipt},
			})
			if err != nil || report.CreatedCount != 0 || len(report.Unresolved) != 1 || report.Unresolved[0].Reason != "copied_source_identity_unverified" {
				t.Fatalf("unproven virtual observation was not rejected: %+v (%v)", report, err)
			}
		})
	}
}

func TestReconcileBatchCaptureConflictAndPreservedRevocation(t *testing.T) {
	ctx := context.Background()
	repo := repository.New(openServiceTestDB(t))
	svc := service.New(repo, fixedClock(500))
	src := domain.InventoryObservation{Provider: "antigravity", PhysicalName: "Shared.json", SourceAuthID: "Shared.json", AuthIndex: "old", AccountSnapshot: "ag-user@example.com.json", ProjectIDSnapshot: "proj"}
	src.FileBackedProven = true
	src.FileSizeBytes, src.FileModTimeMS = 40, 15
	dst := src
	dst.AuthIndex, dst.AccountSnapshot = "new", "user@example.com"
	cap := domain.InventoryCapture{CaptureID: "src-inv-400-000000000001", UpgradeOperationID: 1, CapturedAtMS: 400, Items: []domain.InventoryObservation{src}}
	req := domain.ReconcileUpgradeRequest{
		UpgradeOperationID: 1, SourceCapture: &cap, DestinationInventory: []domain.InventoryObservation{dst},
		SettledReceipts: []domain.SettledImportReceipt{{FileName: "Shared.json", Outcome: "migrated", SourceSHA256: strings.Repeat("a", 64), ExpectedProvider: "antigravity", ExpectedProjectID: "proj", ExpectedFileModTimeMS: 15, ExpectedFileSizeBytes: 40}},
	}
	report, err := svc.ReconcileUpgradeLineage(ctx, req)
	if err != nil || report.CreatedCount != 1 || len(report.Links) != 1 || report.Links[0].SourceCaptureID != cap.CaptureID {
		t.Fatalf("expected capture-backed link: %+v (%v)", report, err)
	}
	if _, err := svc.Unlink(ctx, report.Links[0].LineageKey, "operator_revoked"); err != nil {
		t.Fatal(err)
	}
	report, err = svc.ReconcileUpgradeLineage(ctx, req)
	if err != nil || report.PreservedRevokedCount != 1 || len(report.Links) != 0 {
		t.Fatalf("expected preserved revocation: %+v (%v)", report, err)
	}
	cap.CapturedAtMS++
	if _, err := svc.ReconcileUpgradeLineage(ctx, req); !errors.Is(err, domain.ErrLineageConflict) {
		t.Fatalf("expected conflicting capture replay: %v", err)
	}
	empty := domain.InventoryCapture{CaptureID: "src-inv-600-000000000001", UpgradeOperationID: 1, CapturedAtMS: 600}
	report, err = svc.ReconcileUpgradeLineage(ctx, domain.ReconcileUpgradeRequest{SourceCapture: &empty})
	if err != nil || report.Status != "skipped_no_source_inventory" {
		t.Fatalf("expected persisted empty capture: %+v (%v)", report, err)
	}
	latest, err := svc.LatestSourceInventoryCapture(ctx, 1)
	if err != nil || latest == nil || latest.CaptureID != empty.CaptureID || len(latest.Items) != 0 {
		t.Fatalf("latest capture = %+v (%v)", latest, err)
	}
}

func TestDiscoverExactSelectorsAndPremigrationFacts(t *testing.T) {
	ctx := context.Background()
	db := openServiceTestDB(t)
	repo := repository.New(db)
	svc := service.New(repo, fixedClock(300))
	if _, err := db.Exec(`
		insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms) values
			('cred-1', 1, 'active', 1, 1), ('cred-2', 1, 'active', 1, 1);
		insert into gateway_credential_source_bindings (
			credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name,
			account_snapshot, first_seen_at_ms, last_seen_at_ms
		) values
			('cred-1', 'runtime-1', 'Team.json', 'NEW', 'X_AI', 'Team.json', 'user@example.com', 200, 300),
			('cred-2', 'runtime-1', 'team.json', 'NEW', 'grok', 'team.json', 'lower@example.com', 200, 300);
		insert into usage_events (event_hash, timestamp_ms, timestamp, created_at_ms, provider, model, auth_index,
			auth_provider_snapshot, auth_file_snapshot, account_snapshot) values
			('one', 100, 't', 100, 'unrelated', 'model', 'OLD', ' x-ai ', 'Team.json', 'user@example.com'),
			('two', 100, 't', 100, 'grok', 'model', 'OLD', '', 'team.json', 'lower@example.com'),
			('three', 100, 't', 100, 'gemini', 'model', 'OLD', '', 'Team.json', 'other@example.com');
		drop table upgrade_credential_lineage_links;
	`); err != nil {
		t.Fatal(err)
	}
	var dbPath string
	if err := db.QueryRow("select file from pragma_database_list where name = 'main'").Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	ro, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	readRepo := repository.New(ro)
	facts, err := readRepo.InspectDiscoveryFacts(ctx, "XAI", "")
	if err != nil || facts.LineageTablePresent || facts.ActiveLinks != nil || len(facts.UsageGroups) != 2 || len(facts.ActiveBindings) != 2 {
		t.Fatalf("premigration facts or provider aliases incorrect: %+v (%v)", facts, err)
	}
	candidates, err := service.New(readRepo, nil).Discover(ctx, domain.DiscoveryOptions{Provider: "XAI", OnlyEligible: true})
	if err != nil || len(candidates) != 2 || candidates[0].OldFileName != "Team.json" || candidates[1].OldFileName != "team.json" {
		t.Fatalf("pre-migration exact discovery = %+v (%v)", candidates, err)
	}
	selector := domain.ConfirmLinkRequest{Provider: "grok", OldAuthIndex: "OLD", NewAuthIndex: "NEW", OldFileName: "TEAM.json", NewFileName: "Team.json"}
	if _, _, err := svc.ConfirmLink(ctx, selector); !errors.Is(err, domain.ErrCandidateIneligible) {
		t.Fatalf("case-mismatched selector: %v", err)
	}
	if _, err := db.Exec(`insert into gateway_credential_source_bindings (
		credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name,
		account_snapshot, first_seen_at_ms, last_seen_at_ms
	) values ('cred-2', 'runtime-2', 'Team.json', 'NEW', 'X_AI', 'Team.json', 'user@example.com', 200, 300)`); err != nil {
		t.Fatal(err)
	}
	selector.OldFileName = "Team.json"
	if _, _, err := svc.ConfirmLink(ctx, selector); !errors.Is(err, domain.ErrLineageAmbiguous) {
		t.Fatalf("ambiguous selector: %v", err)
	}
}

func TestDiscoverBindingAndLegacyIdentityBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name, provider, file, sourceID, oldAccount, bindingAccount, oldProject, newProject, bindingID, oldID, wantBlock string
		oldTS, newTS, bindingFirst                                                                                   int64
	}{
		{name: "project mismatch without traffic", provider: "antigravity", oldProject: "old-proj", bindingID: "new-proj", wantBlock: "project_id_mismatch"},
		{name: "project mismatch with traffic", provider: "antigravity", oldProject: "old-proj", newProject: "old-proj", bindingID: "new-proj", newTS: 300, wantBlock: "project_id_mismatch"},
		{name: "binding starts before historical window ends", provider: "antigravity", oldTS: 250, newTS: 300, bindingFirst: 200, wantBlock: "overlapping_activity_window"},
		{name: "nested binding", provider: "antigravity", sourceID: "nested/Team.json", wantBlock: "nested_source_unsupported"},
		{name: "identical display label", provider: "workbuddy", oldAccount: "DisplaySame", bindingAccount: "DisplaySame"},
		{name: "filename stem is not a shared account snapshot", provider: "workbuddy", file: "team.json", oldAccount: "team", bindingAccount: "team", newTS: 300, wantBlock: "insufficient_identity_evidence"},
		{name: "filename stem is not a shared account ID", provider: "workbuddy", file: "team.json", oldAccount: "team.json", bindingAccount: "team.json", oldID: "team", bindingID: "team", newTS: 300, wantBlock: "insufficient_identity_evidence"},
		{name: "provider-stripped stem is not a shared project", provider: "antigravity", file: "antigravity-team.json", oldAccount: "team", bindingAccount: "team", oldProject: "TEAM", bindingID: "TEAM", newTS: 300, wantBlock: "insufficient_identity_evidence"},
		{name: "provider-stripped plain email remains evidence", provider: "antigravity", file: "antigravity-alice@example.com.json", oldAccount: "alice@example.com", bindingAccount: "alice@example.com", newTS: 300},
		{name: "display drift with shared project", provider: "antigravity", oldAccount: "Old Display", bindingAccount: "New Display", oldProject: "proj", bindingID: "proj"},
		{name: "secret-shaped display history", provider: "workbuddy", oldAccount: "Display [cpa_example]", bindingAccount: "DisplaySame", wantBlock: "invalid_identity_snapshot"},
		{name: "secret-shaped project history", provider: "antigravity", oldProject: "path/ghp_example", wantBlock: "invalid_identity_snapshot"},
		{name: "secret-shaped binding source", provider: "workbuddy", sourceID: "id:ghp_example", wantBlock: "invalid_identity_snapshot"},
		{name: "Codex disagrees with new legacy marker", provider: "codex", oldProject: "codex-account-id:v1:ws", newProject: "codex-account-id:v1:other", bindingID: "ws", newTS: 300, wantBlock: "codex_identity_unverified"},
		{name: "Codex malformed legacy marker", provider: "codex", oldProject: "codex-account-id:v1:", bindingID: "ws", wantBlock: "codex_identity_unverified"},
		{name: "Codex legacy workspace on both sides", provider: "codex", oldProject: "codex-account-id:v1:ws", newProject: "codex-account-id:v1:ws", newTS: 300},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			db := openServiceTestDB(t)
			svc := service.New(repository.New(db), fixedClock(500))
			if tt.oldAccount == "" {
				tt.oldAccount, tt.bindingAccount = "user@example.com", "user@example.com"
			}
			if tt.file == "" {
				tt.file = "Team.json"
			}
			if tt.sourceID == "" {
				tt.sourceID = tt.file
			}
			if tt.oldTS == 0 {
				tt.oldTS = 100
			}
			if tt.bindingFirst == 0 {
				tt.bindingFirst = 200
			}
			if _, err := db.Exec("insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms) values ('cred', 1, 'active', 1, 1)"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`insert into gateway_credential_source_bindings (
				credential_id, runtime_identity, source_auth_id, auth_index, provider, physical_name,
				account_snapshot, account_id_snapshot, first_seen_at_ms, last_seen_at_ms
			) values ('cred', 'runtime', ?, 'new', ?, ?, ?, ?, ?, 400)`, tt.sourceID, tt.provider, tt.file, tt.bindingAccount, tt.bindingID, tt.bindingFirst); err != nil {
				t.Fatal(err)
			}
			insertUsage := func(index, account, accountID, project string, ts int64) {
				t.Helper()
				if _, err := db.Exec(`insert into usage_events (event_hash, timestamp_ms, timestamp, created_at_ms, provider,
					model, auth_index, auth_file_snapshot, account_snapshot, auth_account_id_snapshot, auth_project_id_snapshot)
				values (?, ?, 't', ?, ?, 'model', ?, ?, ?, ?, ?)`, index, ts, ts, tt.provider, index, tt.file, account, accountID, project); err != nil {
					t.Fatal(err)
				}
			}
			insertUsage("old", tt.oldAccount, tt.oldID, tt.oldProject, tt.oldTS)
			if tt.newTS != 0 {
				insertUsage("new", tt.bindingAccount, tt.bindingID, tt.newProject, tt.newTS)
			}
			candidates, err := svc.Discover(ctx, domain.DiscoveryOptions{})
			if err != nil || len(candidates) != 1 {
				t.Fatalf("discovery candidates: %+v (%v)", candidates, err)
			}
			c := candidates[0]
			data, err := json.Marshal(c)
			if err != nil || strings.Contains(string(data), "cpa_example") || strings.Contains(string(data), "ghp_example") || !domain.ValidateEvidenceSummary(c.EvidenceSummary) {
				t.Fatal("discovery returned unsafe fields")
			}
			if tt.name == "display drift with shared project" && (c.AccountSnapshot != "" || c.OldAccountSnapshot != "" || c.NewAccountSnapshot != "") {
				t.Fatalf("free-form labels entered discovery output: %+v", c)
			}
			if tt.wantBlock == "" {
				if !c.Eligible || c.Confidence == domain.ConfidenceNone || len(c.BlockReasons) != 0 ||
					(tt.provider == "codex" && (c.AccountIDSnapshot != "ws" || c.Confidence != domain.ConfidenceHigh)) {
					t.Fatalf("expected shared identity: %+v", c)
				}
			} else if c.Eligible || !slices.Contains(c.BlockReasons, tt.wantBlock) {
				t.Fatalf("expected block %q: %+v", tt.wantBlock, c)
			}
			if tt.wantBlock == "insufficient_identity_evidence" {
				_, _, err := svc.ConfirmLink(ctx, domain.ConfirmLinkRequest{
					Provider: tt.provider, OldAuthIndex: "old", OldFileName: tt.file, NewAuthIndex: "new", NewFileName: tt.file,
				})
				if !errors.Is(err, domain.ErrCandidateIneligible) || !strings.Contains(err.Error(), tt.wantBlock) {
					t.Fatalf("ConfirmLink accepted filename-derived identity: %v", err)
				}
			}
		})
	}
}

func TestReconcileNonCodexRequiresSharedStableIdentityAndSourceTimestamp(t *testing.T) {
	for _, tc := range []struct {
		name          string
		sourceProject string
		destProject   string
		copiedModTime int64
		want          string
	}{
		{"no shared account fields", "", "", 15, "insufficient_identity_evidence"},
		{"one-sided account fields", "project-alpha", "", 15, "insufficient_identity_evidence"},
		{"different source modification time", "project-alpha", "project-alpha", 16, "copied_source_identity_unverified"},
		{"matching project and source modification time", "project-alpha", "project-alpha", 15, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const file = "antigravity-alice@example.com.json"
			svc := service.New(repository.New(openServiceTestDB(t)), fixedClock(500))
			old := domain.InventoryObservation{Provider: "antigravity", PhysicalName: file, SourceAuthID: file,
				AuthIndex: "old", ProjectIDSnapshot: tc.sourceProject, FileBackedProven: true, FileSizeBytes: 40, FileModTimeMS: 15, CapturedAtMS: 20}
			current := old
			current.AuthIndex, current.ProjectIDSnapshot = "new", tc.destProject
			report, err := svc.ReconcileUpgradeLineage(context.Background(), domain.ReconcileUpgradeRequest{
				SourceInventory: []domain.InventoryObservation{old}, DestinationInventory: []domain.InventoryObservation{current},
				SettledReceipts: []domain.SettledImportReceipt{{FileName: file, SourceSHA256: strings.Repeat("a", 64), Outcome: "migrated",
					ExpectedProvider: "antigravity", ExpectedProjectID: tc.sourceProject, ExpectedFileModTimeMS: tc.copiedModTime, ExpectedFileSizeBytes: 40}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if report.CreatedCount != 1 || len(report.Unresolved) != 0 {
					t.Fatalf("verified evidence rejected: %+v", report)
				}
			} else if report.CreatedCount != 0 || len(report.Unresolved) != 1 || report.Unresolved[0].Reason != tc.want {
				t.Fatalf("want unresolved %q, got %+v", tc.want, report)
			}
		})
	}
}

func TestDiscoverRejectsMalformedEmailShapedLabelFromHighConfidenceConfirmation(t *testing.T) {
	ctx := context.Background()
	db := openServiceTestDB(t)
	const file = "ag-label.json"
	const badLabel = "team!label@work.example"
	if _, err := db.Exec(`
		insert into gateway_credential_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
		values ('cred-malformed', 1, 'active', 100, 100)
	`); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if _, err := db.Exec(`
		insert into gateway_credential_source_bindings (
			credential_id, runtime_identity, source_auth_id, auth_index,
			provider, physical_name, account_snapshot, account_id_snapshot,
			first_seen_at_ms, last_seen_at_ms, retired_at_ms
		) values ('cred-malformed', 'rt-v2', ?, 'new-idx', 'antigravity', ?, ?, '', 5000, 5000, null)
	`, file, file, badLabel); err != nil {
		t.Fatalf("seed binding: %v", err)
	}
	if _, err := db.Exec(`
		insert into usage_events (
			event_hash, timestamp_ms, timestamp, created_at_ms, provider, model, auth_index,
			auth_provider_snapshot, auth_file_snapshot, account_snapshot, raw_json
		) values
			('mf-1', 1000, '2026-12-01T00:00:00Z', 1000, 'antigravity', 'm', 'old-idx', 'antigravity', ?, ?, '{"auth_id":"ag-label.json"}'),
			('mf-2', 6000, '2026-12-23T00:00:00Z', 6000, 'antigravity', 'm', 'new-idx', 'antigravity', ?, ?, '{"auth_id":"ag-label.json"}')
	`, file, badLabel, file, badLabel); err != nil {
		t.Fatalf("seed usage_events: %v", err)
	}

	svc := service.New(repository.New(db), fixedClock(9000))
	candidates, err := svc.Discover(ctx, domain.DiscoveryOptions{})
	if err != nil || len(candidates) != 1 {
		t.Fatalf("discover malformed label: %+v (%v)", candidates, err)
	}
	c := candidates[0]
	if c.Confidence == domain.ConfidenceHigh {
		t.Fatalf("malformed email-shaped label must not achieve high confidence: %+v", c)
	}
	if c.AccountSnapshot != "" || c.OldAccountSnapshot != "" || c.NewAccountSnapshot != "" {
		t.Fatalf("malformed email-shaped label leaked into candidate snapshot fields: %+v", c)
	}
	batch, err := svc.ConfirmAllEligible(ctx, domain.DiscoveryOptions{}, domain.ConfidenceHigh, "operator_confirmed")
	if err != nil {
		t.Fatalf("ConfirmAllEligible: %v", err)
	}
	if batch.ConfirmedCount != 0 || len(batch.Links) != 0 {
		t.Fatalf("ConfirmAllEligible at high confidence must not persist malformed label link: %+v", batch)
	}
}

func TestLongLocalPartMailboxReconcileAndDistinctMailboxMismatchWithSharedProject(t *testing.T) {
	ctx := context.Background()
	const file = "antigravity-shared.json"
	const longA = "alexandria.montgomery-smith@example.com"
	const longB = "christopher.wellington-jones@example.com"

	t.Run("matching long mailbox reconciles cleanly", func(t *testing.T) {
		svc := service.New(repository.New(openServiceTestDB(t)), fixedClock(500))
		old := domain.InventoryObservation{
			Provider: "antigravity", PhysicalName: file, SourceAuthID: file,
			AuthIndex: "old-idx", AccountSnapshot: longA, ProjectIDSnapshot: "project-alpha",
			FileBackedProven: true, FileSizeBytes: 64, FileModTimeMS: 15, CapturedAtMS: 20,
		}
		dst := old
		dst.AuthIndex = "new-idx"
		report, err := svc.ReconcileUpgradeLineage(ctx, domain.ReconcileUpgradeRequest{
			SourceInventory:      []domain.InventoryObservation{old},
			DestinationInventory: []domain.InventoryObservation{dst},
			SettledReceipts: []domain.SettledImportReceipt{{
				FileName: file, SourceSHA256: strings.Repeat("a", 64), Outcome: "migrated",
				ExpectedProvider: "antigravity", ExpectedEmail: longA, ExpectedProjectID: "project-alpha",
				ExpectedFileModTimeMS: 15, ExpectedFileSizeBytes: 64,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if report.CreatedCount != 1 || len(report.Unresolved) != 0 {
			t.Fatalf("expected long mailbox to reconcile: %+v", report)
		}
	})

	t.Run("distinct long mailboxes with shared project fail closed", func(t *testing.T) {
		svc := service.New(repository.New(openServiceTestDB(t)), fixedClock(500))
		old := domain.InventoryObservation{
			Provider: "antigravity", PhysicalName: file, SourceAuthID: file,
			AuthIndex: "old-idx", AccountSnapshot: longA, ProjectIDSnapshot: "project-alpha",
			FileBackedProven: true, FileSizeBytes: 64, FileModTimeMS: 15, CapturedAtMS: 20,
		}
		dst := old
		dst.AuthIndex = "new-idx"
		dst.AccountSnapshot = longB
		report, err := svc.ReconcileUpgradeLineage(ctx, domain.ReconcileUpgradeRequest{
			SourceInventory:      []domain.InventoryObservation{old},
			DestinationInventory: []domain.InventoryObservation{dst},
			SettledReceipts: []domain.SettledImportReceipt{{
				FileName: file, SourceSHA256: strings.Repeat("a", 64), Outcome: "migrated",
				ExpectedProvider: "antigravity", ExpectedEmail: longA, ExpectedProjectID: "project-alpha",
				ExpectedFileModTimeMS: 15, ExpectedFileSizeBytes: 64,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if report.CreatedCount != 0 || len(report.Unresolved) != 1 || report.Unresolved[0].Reason != "identity_mismatch" {
			t.Fatalf("distinct long mailboxes with shared project must fail closed as identity_mismatch: %+v", report)
		}
	})
}
