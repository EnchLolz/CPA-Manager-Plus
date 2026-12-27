package credentiallineage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	d "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func openHistoryScanFixture(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func execHistoryScanFixture(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func seedHistoryScanUpgrade(t *testing.T, db *sql.DB) {
	t.Helper()
	execHistoryScanFixture(t, db, `insert into upgrade_operations(id, stage, domains_done, source_kind, source_version,
		source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256, created_at_ms, updated_at_ms, verification)
		values(1, 'complete', '["source_copy","cpa_config"]', 'upgraded-legacy','v1.14.10','before','after','manifest',100,150,
		'{"targetMode":"managed","sourceFingerprint":"after","domains":["source_copy","cpa_config"],"observedAtMs":150}')`)
}

func TestHistoryScanRequiresVerifiedBackfillAndExcludesCapture(t *testing.T) {
	ctx := context.Background()
	db := openHistoryScanFixture(t)
	r := New(db)
	assertSnapshot := func(want, wantGate string) {
		t.Helper()
		wantReason := ""
		if want == "waiting" {
			wantReason = d.HistoryWaitingUpgradeVerification
		}
		got, reason, gateReason, summary, err := r.HistoryRunSnapshot(ctx)
		if err != nil || got != want || reason != wantReason || gateReason != wantGate {
			t.Fatalf("HistoryRunSnapshot = (%q, %q, %q, %+v, %v); want (%q, %q, %q, _, nil)", got, reason, gateReason, summary, err, want, wantReason, wantGate)
		}
		if want == "waiting" || want == "idle" {
			if summary != nil {
				t.Fatalf("expected nil summary for %q, got %+v", want, summary)
			}
		} else if summary == nil {
			t.Fatalf("expected non-nil summary for %q", want)
		}
		if got, reason, err := r.HistoryRunProgress(ctx); err != nil || got != want || reason != wantReason {
			t.Fatalf("HistoryRunProgress = (%q, %q, %v); want (%q, %q, nil)", got, reason, err, want, wantReason)
		}
		if got, err := r.HistoryRunState(ctx); err != nil || got != want {
			t.Fatalf("HistoryRunState = %q, %v; want %q", got, err, want)
		}
	}
	assertSnapshot("idle", "")
	seedHistoryScanUpgrade(t, db)
	execHistoryScanFixture(t, db, `update upgrade_operations set source_version='unknown' where id=1`)
	assertSnapshot("complete", "")
	execHistoryScanFixture(t, db, `update upgrade_operations set backup_manifest_sha256='' where id=1`)
	assertSnapshot("waiting", d.HistoryGateUpgradeIncomplete)
	execHistoryScanFixture(t, db, `update upgrade_operations set backup_manifest_sha256='manifest',source_version='v2.0.0-rc.4' where id=1`)
	assertSnapshot("idle", "")
	execHistoryScanFixture(t, db, `update upgrade_operations set source_version='unknown' where id=1`)
	assertSnapshot("complete", "")
	execHistoryScanFixture(t, db, `update upgrade_operations set reconciliation='{"historyMode":"deferred","deferredHistoryBeforeMs":80}' where id=1`)
	assertSnapshot("waiting", d.HistoryGateBackfillIncomplete)
	execHistoryScanFixture(t, db, `insert into upgrade_historical_backfill(id,status,source_path,source_db_sha256,source_fingerprint,hot_cutoff_timestamp_ms)
		values(1,'verifying','source','checksum','before',80)`)
	assertSnapshot("waiting", d.HistoryGateBackfillIncomplete)
	execHistoryScanFixture(t, db, `update upgrade_historical_backfill set status='completed',completed_at_ms=200 where id=1`)
	assertSnapshot("waiting", d.HistoryGateBackfillIncomplete)
	execHistoryScanFixture(t, db, `update upgrade_historical_backfill set verified_at_ms=199 where id=1`)
	assertSnapshot("complete", "")
	execHistoryScanFixture(t, db, `insert into upgrade_source_credential_captures(capture_id,upgrade_operation_id,captured_at_ms,source_base_url)
		values('empty-capture',1,90,'http://127.0.0.1')`)
	assertSnapshot("idle", "")
}

func addHistoryScanBinding(t *testing.T, db *sql.DB, file, index string) {
	t.Helper()
	execHistoryScanFixture(t, db, `insert into gateway_credential_identities(id,revision,lifecycle,created_at_ms,updated_at_ms)
		values(?,1,'active',110,110)`, file)
	execHistoryScanFixture(t, db, `insert into gateway_credential_source_bindings(credential_id,runtime_identity,source_auth_id,auth_index,
		provider,physical_name,account_snapshot,first_seen_at_ms,last_seen_at_ms)
		values(?,'runtime',?,?,'antigravity',?,'alice@example.net',110,110)`, file, file, index, file)
}

func TestHistoryScanPagesRestartTailAndIncrementalBinding(t *testing.T) {
	ctx := context.Background()
	db := openHistoryScanFixture(t)
	seedHistoryScanUpgrade(t, db)
	const file = "antigravity-alice.json"
	addHistoryScanBinding(t, db, file, "current")
	execHistoryScanFixture(t, db, `with recursive rows(n) as (values(1) union all select n+1 from rows where n<2001)
		insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_index,auth_file_snapshot,
			account_snapshot,total_tokens,created_at_ms)
		select 'legacy-'||n,90,'t','m','antigravity','previous',?,'alice@example.net',2,90 from rows`, file)
	addEvent := func(hash, index, account string) {
		t.Helper()
		execHistoryScanFixture(t, db, `insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_index,
			auth_file_snapshot,account_snapshot,total_tokens,created_at_ms) values(?,120,'t','m','antigravity',?,?,?,3,120)`, hash, index, file, account)
	}
	addEvent("first-live", "current", "alice@example.net")

	r := New(db)
	if f, more, err := r.HistoryScanPage(ctx); f != nil || !more || err != nil {
		t.Fatalf("expected a checkpoint after the first page, got %v, %v, %v", f != nil, more, err)
	}
	var checkpoint string
	if err := db.QueryRow(`select checkpoint from upgrade_credential_autolink_runs where file=?`, file).Scan(&checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint == "" || strings.Contains(checkpoint, "alice@example.net") {
		t.Fatal("checkpoint missing or contains account plaintext")
	}
	// Construct a fresh repository; accumulated statistics live on disk.
	r = New(db)
	snapshot, more, err := r.HistoryScanPage(ctx)
	if err != nil || snapshot == nil || !more || len(snapshot.Groups) != 2 {
		t.Fatalf("expected a finished two-generation snapshot after restart: %v, %v, %v", snapshot != nil, more, err)
	}
	group := func(f *HistoryScanFile, index string) *HistoryUsageGroup {
		t.Helper()
		for _, g := range f.Groups {
			if g.AuthIndex == index {
				return g
			}
		}
		t.Fatalf("missing group %q", index)
		return nil
	}
	old, live := group(snapshot, "previous"), group(snapshot, "current")
	if old.EventCount != 2001 || old.Tokens != 4002 || live.EventCount != 1 {
		t.Fatalf("old calls/tokens, live calls = %d/%d/%d", old.EventCount, old.Tokens, live.EventCount)
	}
	c := d.DiscoveryCandidate{Provider: "antigravity", OldAuthIndex: "previous", NewAuthIndex: "current", OldFileName: file,
		NewFileName: file, BindingFirstSeenMS: 110, NewFirstSeenMS: 120}
	h := d.HistoryCandidate{Candidate: c, Evidence: snapshot.Evidence(c, live)}
	addEvent("normal-tail", "current", "alice@example.net")
	if err := checkHistoryEvidence(ctx, db, h); err != nil {
		t.Fatalf("ordinary live append invalidated evidence: %v", err)
	}
	addEvent("conflicting-tail", "current", "different@example.net")
	if err := checkHistoryEvidence(ctx, db, h); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("conflicting append should invalidate evidence, got %v", err)
	}
	if err := r.RefreshHistoryScanFile(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot, _, err = r.HistoryScanPage(ctx)
	if err != nil || snapshot == nil || group(snapshot, "current").EventCount != 3 {
		t.Fatalf("expected to resume into the tail: %v, %v", snapshot != nil, err)
	}
	if err := r.FinishHistoryScanFile(ctx, snapshot, ""); err != nil {
		t.Fatal(err)
	}
	addEvent("ordinary-after-complete", "current", "alice@example.net")
	if state, err := r.HistoryRunState(ctx); state != "complete" || err != nil {
		t.Fatalf("ordinary append requeued the file: %s, %v", state, err)
	}
	// Simulate derived maintenance finishing before the new binding. The
	// file index allows a single seek even with >2,000 unrelated events.
	execHistoryScanFixture(t, db, `create index if not exists idx_usage_events_latest_request_auth_file
		on usage_events(auth_file_snapshot collate nocase, auth_index collate nocase, timestamp_ms desc, id desc)`)
	addHistoryScanBinding(t, db, "new-only.json", "new-only")
	next, _, err := r.HistoryScanPage(ctx)
	if err != nil || next == nil || next.File != "new-only.json" {
		t.Fatalf("expected to scan only the newly bound file, got %v, %v", next != nil, err)
	}
	execHistoryScanFixture(t, db, `update gateway_credential_source_bindings set account_snapshot='other@example.net' where physical_name='new-only.json'`)
	if err := next.Check(ctx, db); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("binding mutation did not invalidate an in-flight scan: %v", err)
	}
	next, _, err = r.HistoryScanPage(ctx)
	if err != nil || next == nil {
		t.Fatalf("expected refreshed file after binding change: %v, %v", next != nil, err)
	}
	if err := r.FinishHistoryScanFile(ctx, next, "new-only"); err != nil {
		t.Fatal(err)
	}
	if got, reason, gateReason, summary, err := r.HistoryRunSnapshot(ctx); got != "waiting" || reason != d.HistoryWaitingNewUsage || gateReason != "" || err != nil ||
		summary == nil || summary.TotalFiles != 2 || summary.CompletedFiles != 1 || summary.WaitingUsageFiles != 1 || summary.PendingFiles != 0 || summary.Discovering {
		t.Fatalf("expected parked destination summary, got (%q, %q, %q, %+v, %v)", got, reason, gateReason, summary, err)
	}
	execHistoryScanFixture(t, db, `insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_index,
		auth_file_snapshot,created_at_ms) values('first-new-only',140,'t','m','antigravity','new-only','new-only.json',140)`)
	if got, reason, gateReason, summary, err := r.HistoryRunSnapshot(ctx); got != "scanning" || reason != "" || gateReason != "" || err != nil ||
		summary == nil || summary.TotalFiles != 2 || summary.CompletedFiles != 1 || summary.PendingFiles != 1 || summary.WaitingUsageFiles != 0 {
		t.Fatalf("first destination event did not wake the parked file: (%q, %q, %q, %+v, %v)", got, reason, gateReason, summary, err)
	}
}

func TestHistoryScanBoundedWithoutFileIndexAndQuietWhenComplete(t *testing.T) {
	ctx := context.Background()
	db := openHistoryScanFixture(t)
	seedHistoryScanUpgrade(t, db)
	execHistoryScanFixture(t, db, `drop index if exists idx_usage_events_latest_request_auth_file`)
	r := New(db)
	if f, more, err := r.HistoryScanPage(ctx); f != nil || more || err != nil {
		t.Fatalf("empty scan = %v %v %v", f, more, err)
	}
	var jobs int
	if err := db.QueryRow(`select count(*) from upgrade_credential_autolink_runs`).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("idle poll created a job: jobs=%d, err=%v", jobs, err)
	}
	const file = "rare.json"
	addHistoryScanBinding(t, db, file, "current")
	addHistoryScanEvents(t, db, "unrelated", "other.json", "elsewhere", 90, historyPageSize)
	addHistoryScanEvents(t, db, "old", file, "previous", 90, 1)
	addHistoryScanEvents(t, db, "new", file, "current", 120, 1)
	if f, more, err := r.HistoryScanPage(ctx); f != nil || !more || err != nil {
		t.Fatalf("first page must stop before rare rows: %v %v %v", f, more, err)
	}
	f, more, err := New(db).HistoryScanPage(ctx)
	if err != nil || !more || f == nil || len(f.Groups) != 2 {
		t.Fatalf("restart did not reach rare rows: %v %v %v", f, more, err)
	}
	if err := r.FinishHistoryScanFile(ctx, f, ""); err != nil {
		t.Fatal(err)
	}
	// A write that only stores the existing cursor still fires a trigger.
	execHistoryScanFixture(t, db, `create trigger reject_history_idle_write before update on upgrade_credential_autolink_runs
		begin select raise(abort, 'idle wrote to the run table'); end`)
	for range 3 {
		if f, more, err := r.HistoryScanPage(ctx); f != nil || more || err != nil {
			t.Fatalf("completed scan = %v %v %v", f, more, err)
		}
	}
	var indexes int
	if err := db.QueryRow(`select count(*) from sqlite_master where type='index' and name in (
		'idx_cred_history_usage_file_id','idx_usage_events_latest_request_auth_file')`).Scan(&indexes); err != nil || indexes != 0 {
		t.Fatalf("history built a usage index: %d, %v", indexes, err)
	}
}

func addHistoryScanEvents(t *testing.T, db *sql.DB, prefix, file, index string, ts int64, count int) {
	t.Helper()
	execHistoryScanFixture(t, db, `with recursive rows(n) as (values(1) union all select n+1 from rows where n<?)
		insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_index,auth_file_snapshot,
			account_snapshot,total_tokens,created_at_ms)
		select ?||n,?,'t','m','antigravity',?,?,'alice@example.net',2,? from rows`, count, prefix, ts, index, file, ts)
}

func TestHistoryScanIndexedRangeIgnoresCaseAliasAndFencesOlderExplicitID(t *testing.T) {
	ctx := context.Background()
	db := openHistoryScanFixture(t)
	seedHistoryScanUpgrade(t, db)
	execHistoryScanFixture(t, db, `create index if not exists idx_usage_events_latest_request_auth_file
		on usage_events(auth_file_snapshot collate nocase,auth_index collate nocase,timestamp_ms desc,id desc)`)
	const file = "case.json"
	addHistoryScanBinding(t, db, file, "current")
	addHistoryScanEvents(t, db, "old", file, "prior", 90, historyPageSize+1)
	addHistoryScanEvents(t, db, "alias", "CASE.json", "different", 95, 1)
	addHistoryScanEvents(t, db, "new", file, "CURRENT", 120, 1)
	r := New(db)
	if f, more, err := r.HistoryScanPage(ctx); f != nil || !more || err != nil {
		t.Fatalf("expected first bounded indexed page: %v %v %v", f, more, err)
	}
	f, _, err := New(db).HistoryScanPage(ctx)
	if err != nil || f == nil || !f.indexed || len(f.Groups) != 2 {
		t.Fatalf("indexed resume did not retain two exact-file groups: %v %v", f, err)
	}
	for _, g := range f.Groups {
		if g.AuthIndex == "prior" && g.EventCount != historyPageSize+1 || g.AuthIndex == "current" && g.EventCount != 1 {
			t.Fatalf("unexpected group counts: %s=%d", g.AuthIndex, g.EventCount)
		}
	}
	execHistoryScanFixture(t, db, `delete from usage_events where event_hash='alias1'`)
	if err := f.Check(ctx, db); err != nil {
		t.Fatalf("case alias changed the exact-file fence: %v", err)
	}
	execHistoryScanFixture(t, db, `insert into usage_events(id,event_hash,timestamp_ms,timestamp,model,provider,auth_index,auth_file_snapshot,created_at_ms)
		values(?,'explicit',99,'t','m','antigravity','prior',?,99)`, historyPageSize+2, file)
	if err := f.Check(ctx, db); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("reused rowid behind the high-water was not fenced: %v", err)
	}
}

func TestHistoryScanChasesFrozenBurstsAndBoundsContinuousAppends(t *testing.T) {
	ctx := context.Background()
	db := openHistoryScanFixture(t)
	seedHistoryScanUpgrade(t, db)
	const file = "tail.json"
	addHistoryScanBinding(t, db, file, "current")
	addHistoryScanEvents(t, db, "old", file, "prior", 90, 1)
	addHistoryScanEvents(t, db, "new", file, "current", 120, 1)
	r := New(db)
	f, _, err := r.HistoryScanPage(ctx)
	if err != nil || f == nil {
		t.Fatalf("initial snapshot: %v, %v", f, err)
	}
	c := d.DiscoveryCandidate{Provider: "antigravity", OldAuthIndex: "prior", NewAuthIndex: "current", OldFileName: file,
		NewFileName: file, BindingFirstSeenMS: 110, NewFirstSeenMS: 120}
	evidenceFor := func(f *HistoryScanFile) d.HistoryCandidate {
		for _, group := range f.Groups {
			if group.AuthIndex == "current" {
				return d.HistoryCandidate{Candidate: c, Evidence: f.Evidence(c, group)}
			}
		}
		t.Fatal("missing live group")
		return d.HistoryCandidate{}
	}
	addHistoryScanEvents(t, db, "burst", file, "current", 120, historyPageSize+1)
	if err := checkHistoryEvidence(ctx, db, evidenceFor(f)); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("unread burst was not fenced: %v", err)
	}
	if err := r.RefreshHistoryScanFile(ctx, f); err != nil {
		t.Fatal(err)
	}
	if f, more, err := r.HistoryScanPage(ctx); err != nil || f != nil || !more {
		t.Fatalf("tail must be checkpointed: %v %v %v", f, more, err)
	}
	f, _, err = New(db).HistoryScanPage(ctx)
	if err != nil || f == nil || f.EvidenceIncomplete || checkHistoryEvidence(ctx, db, evidenceFor(f)) != nil {
		t.Fatalf("quiet burst did not converge: %v %v", f, err)
	}
	if err := r.FinishHistoryScanFile(ctx, f, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.RequestHistoryScan(ctx); err != nil {
		t.Fatal(err)
	}
	f = nil
	for i := range 20 {
		if f != nil {
			if err := r.RefreshHistoryScanFile(ctx, f); err != nil {
				t.Fatal(err)
			}
		}
		f, _, err = r.HistoryScanPage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		addHistoryScanEvents(t, db, fmt.Sprintf("ongoing-%d-", i), file, "current", 121, historyPageSize+1)
		if f != nil && f.EvidenceIncomplete {
			if err := r.FinishHistoryScanFile(ctx, f, ""); err != nil {
				t.Fatal(err)
			}
			if state, err := r.HistoryRunState(ctx); err != nil || state != "complete" {
				t.Fatalf("unverifiable tail did not settle: %s %v", state, err)
			}
			return
		}
	}
	t.Fatal("continuously growing tail kept the scan pending beyond its budget")
}

func TestHistoryScanArchiveGapRejectsProofEvenAfterSnapshot(t *testing.T) {
	ctx := context.Background()
	db := openHistoryScanFixture(t)
	seedHistoryScanUpgrade(t, db)
	const file = "archived.json"
	addHistoryScanBinding(t, db, file, "current")
	addHistoryScanEvents(t, db, "old", file, "prior", 90, 1)
	addHistoryScanEvents(t, db, "new", file, "current", 120, 1)
	r := New(db)
	f, _, err := r.HistoryScanPage(ctx)
	if err != nil || f == nil || f.EvidenceIncomplete {
		t.Fatalf("unexpected initial snapshot: %v %v", f, err)
	}
	c := d.DiscoveryCandidate{Provider: "antigravity", OldAuthIndex: "prior", NewAuthIndex: "current", OldFileName: file,
		NewFileName: file, BindingFirstSeenMS: 110, NewFirstSeenMS: 120}
	h := d.HistoryCandidate{Candidate: c, Evidence: f.Evidence(c, nil)}
	if err := checkHistoryEvidence(ctx, db, h); err != nil {
		t.Fatal(err)
	}
	execHistoryScanFixture(t, db, `update upgrade_operations set legacy_archive_gap_state='sealed' where id=1`)
	if err := checkHistoryEvidence(ctx, db, h); !errors.Is(err, d.ErrHistoryStale) {
		t.Fatalf("archive gap appearing after the read allowed evidence: %v", err)
	}
	f, _, err = r.HistoryScanPage(ctx)
	if err != nil || f == nil || !f.EvidenceIncomplete {
		t.Fatalf("archive gap was not surfaced: %v %v", f, err)
	}
}
