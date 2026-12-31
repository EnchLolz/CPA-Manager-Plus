package credentiallineage

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
)

const mutationHistoryFile = "mutation.json"

func seedMutationHistory(t *testing.T) (*sql.DB, *Repository) {
	t.Helper()
	db := openHistoryScanFixture(t)
	seedHistoryScanUpgrade(t, db)
	addHistoryScanBinding(t, db, mutationHistoryFile, "current")
	addHistoryScanEvents(t, db, "old-first", mutationHistoryFile, "prior", 80, 1)
	addHistoryScanEvents(t, db, "old-last", mutationHistoryFile, "prior", 90, 1)
	addHistoryScanEvents(t, db, "live", mutationHistoryFile, "current", 120, 1)
	return db, New(db)
}

func persistMutationHistory(t *testing.T, r *Repository, state, reason string) d.HistoryItem {
	t.Helper()
	ctx := context.Background()
	f, _, err := r.HistoryScanPage(ctx)
	if err != nil || f == nil || len(f.Groups) != 2 {
		t.Fatalf("expected two generations: %+v, %v", f, err)
	}
	var old, live *HistoryUsageGroup
	for _, g := range f.Groups {
		switch g.AuthIndex {
		case "prior":
			old = g
		case "current":
			live = g
		}
	}
	if old == nil || live == nil {
		t.Fatal("expected old and live usage groups")
	}
	c := d.DiscoveryCandidate{
		Provider: "antigravity", CredentialKind: d.CredentialKindOAuthFile,
		OldFileName: f.File, NewFileName: f.File, OldAuthIndex: old.AuthIndex, NewAuthIndex: live.AuthIndex,
		OldFirstSeenMS: old.MinTimestampMS, OldLastSeenMS: old.MaxTimestampMS,
		NewFirstSeenMS: live.MinTimestampMS, NewLastSeenMS: live.MaxTimestampMS,
		OldEventCount: old.EventCount, NewEventCount: live.EventCount, BindingFirstSeenMS: f.Bindings[0].FirstSeenAtMS,
	}
	h := d.HistoryCandidate{Candidate: c, State: state, Reason: reason, Evidence: f.Evidence(c, live)}
	if err := r.SaveHistoryCandidate(ctx, h, 150, f.Check); err != nil {
		t.Fatal(err)
	}
	if err := r.FinishHistoryScanFile(ctx, f, ""); err != nil {
		t.Fatal(err)
	}
	return mutationHistoryItem(t, r)
}

func mutationHistoryItem(t *testing.T, r *Repository) d.HistoryItem {
	t.Helper()
	items, err := r.HistoryItems(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatalf("history items = %+v, %v", items, err)
	}
	return items[0]
}

func assertMutationHistoryGraph(t *testing.T, r *Repository, wantEmpty bool) {
	t.Helper()
	graph, err := r.LoadActiveLineageGraph(context.Background(), "antigravity")
	if err != nil || graph.Empty() != wantEmpty {
		t.Fatalf("history graph empty should be %t, err = %v", wantEmpty, err)
	}
}

func TestHistoryMutationFencesGraphBeforeRescan(t *testing.T) {
	for _, tc := range []struct {
		name, mutation string
	}{
		{"late old conflicting identity in proven window", `insert into usage_events(event_hash,timestamp_ms,timestamp,model,
			provider,auth_provider_snapshot,auth_index,auth_file_snapshot,account_snapshot,created_at_ms)
			values('collision',85,'t','m','other','antigravity','prior','mutation.json','someone-else@example.net',200)`},
		{"first-generation index reused after cutover", `insert into usage_events(event_hash,timestamp_ms,timestamp,model,
			provider,auth_index,auth_file_snapshot,account_snapshot,created_at_ms)
			values('reuse',135,'t','m','antigravity','prior','mutation.json','alice@example.net',200)`},
		{"conflicting live raw identity", `insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,
			auth_index,auth_file_snapshot,account_snapshot,raw_json,created_at_ms)
			values('different-auth-id',135,'t','m','antigravity','current','mutation.json','alice@example.net','{"auth_id":"different"}',200)`},
		{"update old identity", `update usage_events set account_snapshot='someone-else@example.net' where event_hash='old-first1'`},
		{"update using rowid alias", `update usage_events set rowid=rowid+500 where event_hash='live1'`},
		{"delete old evidence", `delete from usage_events where event_hash='old-last1'`},
		{"retire binding", `update gateway_credential_source_bindings set retired_at_ms=200 where physical_name='mutation.json'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, r := seedMutationHistory(t)
			if item := persistMutationHistory(t, r, "auto_eligible", "stable_account_match"); item.State != "auto_linked" {
				t.Fatalf("initial link not active: %+v", item)
			}
			assertMutationHistoryGraph(t, r, false)
			// No worker runs between mutation commit and these reads.
			execHistoryScanFixture(t, db, tc.mutation)
			assertMutationHistoryGraph(t, r, true)
			if item := mutationHistoryItem(t, r); item.State != "deferred" || item.Reason != "evidence_changed" {
				t.Fatalf("status disagrees with invalidated graph: %+v", item)
			}
			if state, err := r.HistoryRunState(ctx); state != "scanning" || err != nil {
				t.Fatalf("mutated input did not requeue: %q, %v", state, err)
			}
		})
	}
}

func TestHistoryUnrelatedAndEquivalentAppendsDoNotExpireManualProof(t *testing.T) {
	ctx := context.Background()
	db, r := seedMutationHistory(t)
	item := persistMutationHistory(t, r, "needs_review", "insufficient_identity_evidence")
	addHistoryScanEvents(t, db, "traffic", "another.json", "other", 140, historyPageSize+1)
	addHistoryScanEvents(t, db, "live-more", mutationHistoryFile, "current", 135, 2)
	addHistoryScanEvents(t, db, "case-alias", "Mutation.json", "current", 85, 1)
	execHistoryScanFixture(t, db, `insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_index,
		auth_file_snapshot,account_snapshot,raw_json,created_at_ms) values
		('metadata-only',140,'t','m','antigravity','current','mutation.json','alice@example.net','{"request":"irrelevant"}',200),
		('different-provider',140,'t','m','codex','something-else','mutation.json','unrelated@example.net','',200)`)
	if state, err := r.HistoryRunState(ctx); state != "complete" || err != nil {
		t.Fatalf("benign appends requeued the proof: %q, %v", state, err)
	}
	if err := r.DecideHistory(ctx, "confirm", item.ID, item.Revision, 201); err != nil {
		t.Fatalf("late confirmation over unrelated or same-identity tail: %v", err)
	}
	assertMutationHistoryGraph(t, r, false)
	item = mutationHistoryItem(t, r)
	if item.State != "confirmed" {
		t.Fatalf("confirmation not reflected in status: %+v", item)
	}
	if err := r.DecideHistory(ctx, "revoke", item.ID, item.Revision, 202); err != nil {
		t.Fatal(err)
	}
	execHistoryScanFixture(t, db, `update usage_events set total_tokens=total_tokens+1 where event_hash='old-first1'`)
	if state, err := r.HistoryRunState(ctx); state != "scanning" || err != nil {
		t.Fatalf("mutation did not requeue revoked proof: %q, %v", state, err)
	}
	// Use the file-index path so this revalidation does not traverse the unrelated tail.
	execHistoryScanFixture(t, db, `create index if not exists idx_usage_events_latest_request_auth_file
		on usage_events(auth_file_snapshot collate nocase,auth_index collate nocase,timestamp_ms desc,id desc)`)
	revoked := persistMutationHistory(t, r, "auto_eligible", "stable_account_match")
	if revoked.ID != item.ID || revoked.State != "revoked" {
		t.Fatalf("eligible rescan restored revoked history: %+v", revoked)
	}
	assertMutationHistoryGraph(t, r, true)
	if err := r.DecideHistory(ctx, "confirm", item.ID, item.Revision, 203); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("stale pre-revoke revision was accepted: %v", err)
	}
}

func TestHistoryManualDecisionRejectsMutatedProofBeforeRescan(t *testing.T) {
	ctx := context.Background()
	db, r := seedMutationHistory(t)
	item := persistMutationHistory(t, r, "needs_review", "insufficient_identity_evidence")
	execHistoryScanFixture(t, db, `update usage_events set auth_file_snapshot='other.json' where event_hash='old-first1'`)
	if err := r.DecideHistory(ctx, "confirm", item.ID, item.Revision, 201); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("old proof permitted confirmation before revalidation: %v", err)
	}
	if item := mutationHistoryItem(t, r); item.State != "deferred" {
		t.Fatalf("stale candidate is still offered for confirmation: %+v", item)
	}
	assertMutationHistoryGraph(t, r, true)
}
