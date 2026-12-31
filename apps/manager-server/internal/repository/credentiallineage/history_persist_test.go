package credentiallineage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func openHistoryPersistDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func historyPersistFixture() d.HistoryCandidate {
	h := d.HistoryCandidate{
		Candidate: d.DiscoveryCandidate{
			CredentialKind: d.CredentialKindOAuthFile, Provider: "codex",
			OldFileName: "private-user@example.com.json", NewFileName: "private-user@example.com.json",
			OldAuthIndex: "1234567890abcdef", NewAuthIndex: "fedcba0987654321",
			OldEventCount: 1, NewEventCount: 1, OldFirstSeenMS: 10, OldLastSeenMS: 10,
			NewFirstSeenMS: 30, NewLastSeenMS: 30, BindingFirstSeenMS: 25,
			AccountSnapshot: "private-user@example.com", AccountIDSnapshot: "stable-account-id",
			OldSourceAuthID: "private-source-id", ProjectIDSnapshot: "private-project-id",
		},
		State: "needs_review", Reason: "insufficient_identity_evidence", OldTokens: 2, NewTokens: 3,
	}
	f := HistoryScanFile{Gate: historyDigest("fixture"), Bindings: []ActiveCredentialBinding{{BindingID: 1}}}
	h.Evidence = f.Evidence(h.Candidate, nil)
	return h
}

func acceptHistoryScan(context.Context, HistoryReader) error { return nil }

func persistHistoryTestItem(t *testing.T, repo *Repository, h d.HistoryCandidate) d.HistoryItem {
	t.Helper()
	ctx := context.Background()
	if err := repo.SaveHistoryCandidate(ctx, h, 100, acceptHistoryScan); err != nil {
		t.Fatal(err)
	}
	items, err := repo.HistoryItems(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("HistoryItems = %+v, %v", items, err)
	}
	return items[0]
}

func TestHistoryCandidateFenceReplayAndPrivacy(t *testing.T) {
	ctx := context.Background()
	db := openHistoryPersistDB(t)
	r := New(db)
	h := historyPersistFixture()
	check := func(context.Context, HistoryReader) error { return d.ErrHistoryStale }
	if err := r.SaveHistoryCandidate(ctx, h, 100, check); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("stale scan = %v", err)
	}
	if items, err := r.HistoryItems(ctx); err != nil || items == nil || len(items) != 0 {
		t.Fatalf("stale scan wrote items: %+v, %v", items, err)
	}
	item := persistHistoryTestItem(t, r, h)
	if replay := persistHistoryTestItem(t, r, h); !reflect.DeepEqual(item, replay) {
		t.Fatalf("identical replay changed item: %+v -> %+v", item, replay)
	}
	if item.Revision < 1 || item.Revision > maxHistoryRevision || item.ID == "" ||
		item.OldCalls != 1 || item.NewTokens != 3 || item.State != "needs_review" {
		t.Fatalf("unexpected item: %+v", item)
	}
	var fileKey, accountMask, evidence string
	if err := db.QueryRowContext(ctx, `select file_key, account_mask, evidence
		from upgrade_credential_autolink_candidates where id = ?`, item.ID).Scan(&fileKey, &accountMask, &evidence); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{h.Candidate.OldFileName, h.Candidate.AccountSnapshot, h.Candidate.AccountIDSnapshot,
		h.Candidate.OldSourceAuthID, h.Candidate.ProjectIDSnapshot} {
		if strings.Contains(string(payload)+fileKey+accountMask+evidence, raw) {
			t.Fatalf("history exposed %q", raw)
		}
	}
	for _, raw := range []string{h.Candidate.OldAuthIndex, h.Candidate.NewAuthIndex, h.Evidence} {
		if strings.Contains(string(payload), raw) {
			t.Fatalf("history API exposed %q", raw)
		}
	}
	bad := h
	bad.Evidence = `{"account":"private-user@example.com"}`
	if err := r.SaveHistoryCandidate(ctx, bad, 100, acceptHistoryScan); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("arbitrary evidence accepted: %v", err)
	}
	h.State, h.Reason = "blocked", "identity_conflict"
	changed := persistHistoryTestItem(t, r, h)
	if changed.ID != item.ID || changed.Revision <= item.Revision || changed.State != "blocked" {
		t.Fatalf("changed assessment = %+v (before %+v)", changed, item)
	}
	for _, revision := range []int64{item.Revision, changed.Revision, maxHistoryRevision + 1} {
		if err := r.DecideHistory(ctx, "confirm", item.ID, revision, 200); !errors.Is(err, d.ErrHistoryStale) {
			t.Fatalf("blocked/stale confirm on %d = %v", revision, err)
		}
	}
}

func seedHistoryPersistLink(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	if err := withImmediateTx(context.Background(), db, func(tx *sql.Conn) error {
		return writeHistoryLink(context.Background(), tx, id, "active", d.ProvenanceHistoryAuto, 100)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryRevokeSurvivesEligibleScanAndRequiresFreshProof(t *testing.T) {
	ctx := context.Background()
	db := openHistoryPersistDB(t)
	r := New(db)
	h := historyPersistFixture()
	item := persistHistoryTestItem(t, r, h)
	seedHistoryPersistLink(t, db, item.ID)
	if err := r.DecideHistory(ctx, "revoke", item.ID, item.Revision, 110); err != nil {
		t.Fatal(err)
	}
	h.State, h.Reason = "auto_eligible", "stable_account_match"
	revoked := persistHistoryTestItem(t, r, h)
	if revoked.ID != item.ID || revoked.Revision <= item.Revision || revoked.State != "revoked" || revoked.Reason != "evidence_changed" {
		t.Fatalf("eligible replay changed revocation: %+v", revoked)
	}
	if err := r.DecideHistory(ctx, "confirm", revoked.ID, revoked.Revision, 120); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("confirm with no active evidence = %v", err)
	}
	if err := r.DecideHistory(ctx, "revoke", revoked.ID, item.Revision, 120); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("revoke with old revision = %v", err)
	}
}

func TestExplicitWriteSupersedesHistoryWithoutResurrection(t *testing.T) {
	ctx := context.Background()
	db := openHistoryPersistDB(t)
	r := New(db)
	h := historyPersistFixture()
	item := persistHistoryTestItem(t, r, h)
	seedHistoryPersistLink(t, db, item.ID)
	graph, err := r.LoadActiveLineageGraph(ctx, "codex")
	if err != nil || !graph.Empty() {
		t.Fatalf("bindingless record leaked into query graph: %v", err)
	}
	if links, err := r.ListLinks(ctx, d.ListFilter{}); err != nil || len(links) != 0 {
		t.Fatalf("explicit lane listed history: %+v, %v", links, err)
	}

	explicit := historyEdge(h.Candidate, d.ProvenanceOperatorConfirmed)
	explicit.NewAuthIndex = "another-index"
	explicit.LineageKey = ""
	link, created, err := r.UpsertLink(ctx, explicit)
	if err != nil || !created {
		t.Fatalf("explicit write lost precedence: %+v, %v, %v", link, created, err)
	}
	shadowed := persistHistoryTestItem(t, r, h)
	if shadowed.ID != item.ID || shadowed.Revision <= item.Revision || shadowed.State != "blocked" {
		t.Fatalf("overlapping history was not superseded: %+v", shadowed)
	}
	v, err := readHistoryRecord(db.QueryRowContext(ctx, historySelect+" where c.id = ?", item.ID))
	if err != nil || v.linkStatus != "inactive" {
		t.Fatalf("history lane remained active: %q, %v", v.linkStatus, err)
	}
	if _, err := r.RevokeLink(ctx, link.LineageKey, "operator-revoked", 200); err != nil {
		t.Fatal(err)
	}
	graph, err = r.LoadActiveLineageGraph(ctx, "codex")
	if err != nil || !graph.Empty() {
		t.Fatalf("revoking explicit lineage revived history: %v", err)
	}
}

func TestHistoryItemsFullResolvesVerifiedLiveBindingOnly(t *testing.T) {
	ctx := context.Background()
	db := openHistoryPersistDB(t)
	r := New(db)
	h := historyPersistFixture()
	h.State, h.Reason = "deferred", "awaiting_new_usage"
	seedHistoryScanUpgrade(t, db)
	h.Candidate.BindingFirstSeenMS = 110
	h.Candidate.NewFirstSeenMS, h.Candidate.NewLastSeenMS = 0, 0
	h.Candidate.NewEventCount, h.NewTokens = 0, 0
	if _, err := db.ExecContext(ctx, `insert into gateway_credential_identities(id,revision,lifecycle,created_at_ms,updated_at_ms)
		values('cred-1',1,'active',25,25)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `insert into gateway_credential_source_bindings(
		credential_id,runtime_identity,source_auth_id,auth_index,provider,physical_name,account_snapshot,account_id_snapshot,first_seen_at_ms,last_seen_at_ms)
		values('cred-1','runtime',?,?,?,?,?,?,110,110)`,
		h.Candidate.NewFileName, h.Candidate.NewAuthIndex, h.Candidate.Provider,
		h.Candidate.NewFileName, h.Candidate.AccountSnapshot, h.Candidate.AccountIDSnapshot); err != nil {
		t.Fatal(err)
	}
	gate, err := readHistoryGate(ctx, db)
	if err != nil || gate.state != "ready" {
		t.Fatalf("expected ready history gate: %+v, %v", gate, err)
	}
	bindings, err := historyBindings(ctx, db, h.Candidate.NewFileName)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("expected one active binding: %+v, %v", bindings, err)
	}
	scan := HistoryScanFile{Gate: gate.fingerprint, Bindings: bindings}
	h.Evidence = scan.Evidence(h.Candidate, nil)

	item := persistHistoryTestItem(t, r, h)
	if item.FullAccount != "" {
		t.Fatalf("default masked HistoryItems exposed full fields: %+v", item)
	}

	fullItems, err := r.HistoryItemsFull(ctx)
	if err != nil || len(fullItems) != 1 {
		t.Fatalf("HistoryItemsFull = %+v, %v", fullItems, err)
	}
	got := fullItems[0]
	if got.FullAccount != h.Candidate.AccountSnapshot {
		t.Fatalf("HistoryItemsFull mismatch: %+v", got)
	}
	if got.Account != item.Account || got.OldIndex != item.OldIndex || got.NewIndex != item.NewIndex {
		t.Fatalf("HistoryItemsFull mutated masked fields: got=%+v want=%+v", got, item)
	}

	// Updating the same binding in place must not expose its new owner under the old row.
	execHistoryScanFixture(t, db, `update gateway_credential_source_bindings set account_snapshot='another@example.com'`)
	fullItems, err = r.HistoryItemsFull(ctx)
	if err != nil || len(fullItems) != 1 || fullItems[0].FullAccount != "" {
		t.Fatalf("changed binding must remain masked: %+v, %v", fullItems, err)
	}
	// Even after reassessment, identifiers and file paths are not account labels.
	for _, label := range []string{"", "project-private-id", h.Candidate.NewFileName} {
		execHistoryScanFixture(t, db, `update gateway_credential_source_bindings set account_snapshot=?`, label)
		bindings, err = historyBindings(ctx, db, h.Candidate.NewFileName)
		if err != nil {
			t.Fatal(err)
		}
		scan.Bindings = bindings
		h.Evidence = scan.Evidence(h.Candidate, nil)
		persistHistoryTestItem(t, r, h)
		fullItems, err = r.HistoryItemsFull(ctx)
		if err != nil || len(fullItems) != 1 || fullItems[0].FullAccount != "" {
			t.Fatalf("non-account label must remain masked: %+v, %v", fullItems, err)
		}
	}
	execHistoryScanFixture(t, db, `update gateway_credential_source_bindings set account_snapshot=?`, h.Candidate.AccountSnapshot)
	bindings, err = historyBindings(ctx, db, h.Candidate.NewFileName)
	if err != nil {
		t.Fatal(err)
	}
	scan.Bindings = bindings
	h.Evidence = scan.Evidence(h.Candidate, nil)
	persistHistoryTestItem(t, r, h)
	execHistoryScanFixture(t, db, `update gateway_credential_identities set lifecycle='missing' where id='cred-1'`)
	fullItems, err = r.HistoryItemsFull(ctx)
	if err != nil || len(fullItems) != 1 || fullItems[0].FullAccount != "" {
		t.Fatalf("missing credential exposed full account: %+v, %v", fullItems, err)
	}
	execHistoryScanFixture(t, db, `update gateway_credential_identities set lifecycle='active' where id='cred-1'`)

	// Retired binding must not expose full account label.
	if _, err := db.ExecContext(ctx, `update gateway_credential_source_bindings set retired_at_ms=50`); err != nil {
		t.Fatal(err)
	}
	fullItems, err = r.HistoryItemsFull(ctx)
	if err != nil || len(fullItems) != 1 || fullItems[0].FullAccount != "" {
		t.Fatalf("retired binding exposed full account: %+v, %v", fullItems, err)
	}
}
