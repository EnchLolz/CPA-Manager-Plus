package credentiallineage

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

func TestHistoryReplacementRetiresOrphanWithoutLosingRevocation(t *testing.T) {
	for _, tc := range []struct {
		name, destination string
		revoke            bool
	}{
		{"active, overlapping pair", "replacement", false},
		{"revoked, overlapping pair", "replacement", true},
		{"active, reused pair", "current", false},
		{"revoked, reused pair", "current", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, r := seedMutationHistory(t)
			old := persistMutationHistory(t, r, "auto_eligible", "stable_account_match")
			if old.State != "auto_linked" {
				t.Fatalf("initial history = %+v", old)
			}
			wantStatus, wantState := "inactive", "deferred"
			if tc.revoke {
				if err := r.DecideHistory(ctx, "revoke", old.ID, old.Revision, 160); err != nil {
					t.Fatal(err)
				}
				old = mutationHistoryItem(t, r)
				if old.State != "revoked" || old.Reason != "operator_revoked" {
					t.Fatalf("valid revocation not restorable: %+v", old)
				}
				wantStatus, wantState = "revoked", "revoked"
			}

			execHistoryScanFixture(t, db, `update gateway_credential_source_bindings
				set retired_at_ms=170 where physical_name=?`, mutationHistoryFile)
			assertMutationHistoryGraph(t, r, true)
			orphan := mutationHistoryItem(t, r)
			if orphan.State != wantState || orphan.Reason != "evidence_changed" {
				t.Fatalf("orphan before next scan = %+v", orphan)
			}
			if err := r.DecideHistory(ctx, "confirm", orphan.ID, orphan.Revision, 175); !errors.Is(err, d.ErrHistoryStale) {
				t.Fatalf("orphan confirmed before scan: %v", err)
			}

			execHistoryScanFixture(t, db, `insert into gateway_credential_source_bindings
				(credential_id,runtime_identity,source_auth_id,auth_index,provider,physical_name,account_snapshot,first_seen_at_ms,last_seen_at_ms)
				values(?,'runtime',?,?,'antigravity',?,'alice@example.net',180,180)`,
				mutationHistoryFile, mutationHistoryFile, tc.destination, mutationHistoryFile)
			if tc.destination != "current" {
				addHistoryScanEvents(t, db, "replacement", mutationHistoryFile, tc.destination, 190, 1)
			}
			f, _, err := r.HistoryScanPage(ctx)
			if err != nil || f == nil || len(f.Bindings) != 1 {
				t.Fatalf("replacement snapshot = %+v, %v", f, err)
			}
			var prior, live *HistoryUsageGroup
			for _, g := range f.Groups {
				switch g.AuthIndex {
				case "prior":
					prior = g
				case tc.destination:
					live = g
				}
			}
			if prior == nil || live == nil {
				t.Fatalf("missing prior or destination usage: %+v", f.Groups)
			}
			c := d.DiscoveryCandidate{
				Provider: "antigravity", CredentialKind: d.CredentialKindOAuthFile,
				OldFileName: f.File, NewFileName: f.File, OldAuthIndex: prior.AuthIndex, NewAuthIndex: live.AuthIndex,
				OldFirstSeenMS: prior.MinTimestampMS, OldLastSeenMS: prior.MaxTimestampMS,
				NewFirstSeenMS: live.MinTimestampMS, NewLastSeenMS: live.MaxTimestampMS,
				OldEventCount: prior.EventCount, NewEventCount: live.EventCount, BindingFirstSeenMS: f.Bindings[0].FirstSeenAtMS,
			}
			h := d.HistoryCandidate{Candidate: c, State: "needs_review", Reason: "ambiguous_generations", Evidence: f.Evidence(c, live)}
			for range 2 {
				if err := r.SaveHistoryCandidate(ctx, h, 200, f.Check); err != nil {
					t.Fatal(err)
				}
			}
			v := historyOrphanTestRecord(t, db, old.ID)
			if !v.orphaned() || v.linkStatus != wantStatus || v.item.Revision <= old.Revision {
				t.Fatalf("old history not durably retired: %+v", v)
			}
			if err := r.DecideHistory(ctx, "confirm", old.ID, v.item.Revision, 210); !errors.Is(err, d.ErrHistoryStale) {
				t.Fatalf("retired candidate confirmed after replacement: %v", err)
			}
			items, err := r.HistoryItems(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if tc.destination == "current" {
				if len(items) != 1 || items[0].State != wantState || items[0].Reason != "evidence_changed" {
					t.Fatalf("replacement reused orphaned pair: %+v", items)
				}
				assertMutationHistoryGraph(t, r, true)
				return
			}
			if len(items) != 2 {
				t.Fatalf("replacement candidate missing: %+v", items)
			}
			for _, item := range items {
				if item.ID == old.ID {
					continue
				}
				if item.State != "needs_review" || item.Reason != "ambiguous_generations" {
					t.Fatalf("orphan blocked the replacement: %+v", item)
				}
				if err := r.DecideHistory(ctx, "confirm", item.ID, item.Revision, 210); err != nil {
					t.Fatalf("replacement could not be confirmed: %v", err)
				}
			}
			assertMutationHistoryGraph(t, r, false)
		})
	}
}

func TestHistoryLiveOverlappingClaimIsNotRetired(t *testing.T) {
	ctx := context.Background()
	db, r := seedMutationHistory(t)
	old := persistMutationHistory(t, r, "auto_eligible", "stable_account_match")
	before := historyOrphanTestRecord(t, db, old.ID)

	h := historyPersistFixture()
	c := &h.Candidate
	c.Provider, c.OldFileName, c.NewFileName = "antigravity", mutationHistoryFile, mutationHistoryFile
	c.OldAuthIndex, c.NewAuthIndex, c.BindingFirstSeenMS = "other-old", "current", 110
	f := HistoryScanFile{Gate: historyDigest("fixture")}
	h.Evidence = f.Evidence(*c, nil)
	if err := r.SaveHistoryCandidate(ctx, h, 200, acceptHistoryScan); err != nil {
		t.Fatal(err)
	}
	items, err := r.HistoryItems(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("history items = %+v, %v", items, err)
	}
	for _, item := range items {
		if item.ID != old.ID && (item.State != "blocked" || item.Reason != "existing_lineage_conflict") {
			t.Fatalf("live claim did not block overlapping candidate: %+v", item)
		}
	}
	if after := historyOrphanTestRecord(t, db, old.ID); after != before {
		t.Fatalf("live history was changed: %+v -> %+v", before, after)
	}
	assertMutationHistoryGraph(t, r, false)
}

func TestHistoryBlockedRevocationCannotBeRestored(t *testing.T) {
	ctx := context.Background()
	db, r := seedMutationHistory(t)
	item := persistMutationHistory(t, r, "auto_eligible", "stable_account_match")
	if err := r.DecideHistory(ctx, "revoke", item.ID, item.Revision, 160); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.UpsertLink(ctx, d.LineageLink{
		Provider: "antigravity", CredentialKind: d.CredentialKindOAuthFile,
		OldFileName: mutationHistoryFile, NewFileName: mutationHistoryFile,
		OldAuthIndex: "prior", NewAuthIndex: "explicit", ProvenanceKind: d.ProvenanceOperatorConfirmed,
		ValidFromMS: 80, ValidUntilMS: 90,
	}); err != nil {
		t.Fatal(err)
	}
	blocked := mutationHistoryItem(t, r)
	if blocked.State != "blocked" || blocked.Reason != "existing_lineage_conflict" {
		t.Fatalf("revocation concealed the blocking claim: %+v", blocked)
	}
	if v := historyOrphanTestRecord(t, db, item.ID); v.linkStatus != "revoked" {
		t.Fatalf("blocking claim removed the revocation: %+v", v)
	}
	if err := r.DecideHistory(ctx, "confirm", blocked.ID, blocked.Revision, 170); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("blocked revocation restored: %v", err)
	}
}

func TestHistoryRetirementWithoutReplacementCandidate(t *testing.T) {
	ctx := context.Background()
	db, r := seedMutationHistory(t)
	old := persistMutationHistory(t, r, "auto_eligible", "stable_account_match")
	execHistoryScanFixture(t, db, `update gateway_credential_source_bindings
		set retired_at_ms=170 where physical_name=?`, mutationHistoryFile)
	if err := withImmediateTx(ctx, db, func(tx *sql.Conn) error {
		return retireOrphanedHistory(ctx, tx, mutationHistoryFile, "", 180)
	}); err != nil {
		t.Fatal(err)
	}
	v := historyOrphanTestRecord(t, db, old.ID)
	if !v.orphaned() || v.linkStatus != "inactive" || v.item.Revision <= old.Revision {
		t.Fatalf("file-wide cleanup did not retire orphan: %+v", v)
	}
	assertMutationHistoryGraph(t, r, true)
}

func historyOrphanTestRecord(t *testing.T, db *sql.DB, id string) historyRecord {
	t.Helper()
	v, err := readHistoryRecord(db.QueryRowContext(context.Background(), historySelect+" where c.id = ?", id))
	if err != nil {
		t.Fatal(err)
	}
	return v
}
