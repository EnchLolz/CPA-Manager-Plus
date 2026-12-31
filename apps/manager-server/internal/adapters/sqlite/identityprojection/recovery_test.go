package identityprojection

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
)

// catchUpUntilSettled drives the repository the way the worker does: bounded
// batches of one event until the projection stops reporting pending work. A
// cap keeps a stuck recovery from looping forever in tests.
func catchUpUntilSettled(t *testing.T, repo ports.Repository, nowMS int64) {
	t.Helper()
	catchUpUntilSettledContext(t, context.Background(), repo, nowMS)
}

func catchUpUntilSettledContext(t *testing.T, ctx context.Context, repo ports.Repository, nowMS int64) {
	t.Helper()
	for i := range 100 {
		res, err := repo.CatchUp(ctx, 1, nowMS+int64(i))
		if err != nil {
			t.Fatalf("CatchUp batch %d: %v", i, err)
		}
		if !res.Pending {
			return
		}
	}
	t.Fatal("CatchUp did not settle within 100 batches")
}

// archiveTestEvent is a single usage_events row that an archive run may delete.
type archiveTestEvent struct {
	id       int64
	hash     string
	reqID    string
	ts       int64
	keyHash  string
	authID   string
	raw      string
	deleted  bool
	project  bool
	ledger   bool
	skipRaw  bool
	extraSQL []string
}

// archiveEventRefFixture writes one archived event reference: the archive run
// and segment rows on first use, the ledger row, the ref row, and the raw
// deletion when requested. Callers keep raw usage_events rows in place by
// leaving deleted false, which models retained raw history.
func insertArchiveRefs(t *testing.T, db *sql.DB, runID, segmentName string, events ...archiveTestEvent) {
	t.Helper()
	if _, err := db.Exec(`insert or ignore into usage_archive_runs(id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms)
		values(?, 'manual', 1, 'gzip-jsonl-v1', 'completed', 1000000, ?, ?, 1, 1)`, runID, len(events), len(events)); err != nil {
		t.Fatalf("insert archive run: %v", err)
	}
	if _, err := db.Exec(`insert or ignore into usage_archive_segments(run_id, sequence, status, file_name, first_event_id, last_event_id, min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes, content_sha256, event_hash_digest, created_at_ms)
		values(?, 1, 'verified', ?, ?, ?, ?, ?, ?, 1, 1, 'sha', 'digest', 1)`,
		runID, segmentName, events[0].id, events[len(events)-1].id, events[0].ts, events[len(events)-1].ts, len(events)); err != nil {
		t.Fatalf("insert archive segment: %v", err)
	}
	for _, ev := range events {
		if ev.ledger || ev.deleted {
			if _, err := db.Exec(`insert or ignore into usage_event_identity_ledger(event_hash, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms)
				values(?, ?, 0, 1, 1)`, ev.hash, ev.ts); err != nil {
				t.Fatalf("insert archive ledger row %s: %v", ev.hash, err)
			}
		}
		var deletedAt any
		if ev.deleted {
			deletedAt = int64(2)
		}
		if _, err := db.Exec(`insert into usage_archive_event_refs(event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
			values(?, ?, 1, ?, ?, 1, ?)`, ev.hash, runID, ev.id, ev.ts, deletedAt); err != nil {
			t.Fatalf("insert archive ref %s: %v", ev.hash, err)
		}
		if ev.deleted {
			if _, err := db.Exec(`delete from usage_events where id = ?`, ev.id); err != nil {
				t.Fatalf("delete archived raw %d: %v", ev.id, err)
			}
		}
	}
}

// seedArchivedProjectionEvent inserts and projects one event under a stable
// API-key binding, then returns the projected row so tests can archive its raw
// row while the canonical projection stays authoritative.
func seedProjectedEvent(t *testing.T, db *sql.DB, repo ports.Repository, ev archiveTestEvent) *ports.UsageIdentityProjection {
	t.Helper()
	if ev.raw == "" {
		ev.raw = "{}"
	}
	insertTestUsageEvent(t, db, ev.id, ev.hash, ev.reqID, ev.ts, ev.keyHash, ev.raw)
	catchUpUntilSettled(t, repo, ev.ts+100)
	proj, err := repo.GetProjectionByEventID(context.Background(), ev.id)
	if err != nil || proj == nil {
		t.Fatalf("projection for event %d = %+v, err = %v", ev.id, proj, err)
	}
	return proj
}

func stateSnapshot(t *testing.T, repo ports.Repository) ports.State {
	t.Helper()
	state, err := repo.GetState(context.Background())
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	return state
}

func requireProjectionIntact(t *testing.T, repo ports.Repository, want *ports.UsageIdentityProjection) {
	t.Helper()
	got, err := repo.GetProjectionByEventID(context.Background(), want.UsageEventID)
	if err != nil || got == nil {
		t.Fatalf("projection %d lost: %+v err=%v", want.UsageEventID, got, err)
	}
	if got.APIKeyState != want.APIKeyState || got.CredentialState != want.CredentialState ||
		!equalStringPtr(got.APIKeyID, want.APIKeyID) || !equalStringPtr(got.CredentialID, want.CredentialID) ||
		got.EventHash != want.EventHash || got.EvidenceTimestampMS != want.EvidenceTimestampMS {
		t.Fatalf("projection %d changed: got %+v want %+v", want.UsageEventID, got, want)
	}
}

func equalStringPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// A leftover error checkpoint (e.g. from the old fail-closed behaviour) must
// not block a new binding revision from verifying archived evidence and
// replaying the backlog under the new bindings.
func TestArchiveRecoveryRecoversFromErrorWithBacklog(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("error-backlog-key")
	insertTestAPIKeyIdentity(t, db, "key-a")
	insertTestAPIKeyBinding(t, db, "key-a", "rt-1", hash, 100, nil)
	archived := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "err-ev-1", reqID: "req-1", ts: 200, keyHash: hash})
	insertArchiveRefs(t, db, "run-err", "seg-err", archiveTestEvent{id: 1, hash: "err-ev-1", reqID: "req-1", ts: 200, keyHash: hash, deleted: true})

	// Simulate a durable error checkpoint recorded by an earlier run.
	if err := repo.RecordFailure(ctx, errors.New("previous archive failure"), 300); err != nil {
		t.Fatal(err)
	}
	state := stateSnapshot(t, repo)
	if state.Status != "error" || state.LastError == "" {
		t.Fatalf("setup did not record error state: %+v", state)
	}

	// The binding revision changes; the new key owns only new events.
	insertTestAPIKeyIdentity(t, db, "key-b")
	insertTestAPIKeyBinding(t, db, "key-b", "rt-2", sha256Hex("fresh-key"), 500, nil)
	insertTestUsageEvent(t, db, 2, "err-ev-2", "req-2", 600, sha256Hex("fresh-key"), "{}")

	catchUpUntilSettled(t, repo, 700)
	after := stateSnapshot(t, repo)
	if after.Status != "ready" || after.LastError != "" {
		t.Fatalf("recovery state = %+v, want ready without error", after)
	}
	if after.LastProcessedEventID != 2 {
		t.Fatalf("checkpoint = %+v, want event 2", after)
	}
	requireProjectionIntact(t, repo, archived)
	fresh, err := repo.GetProjectionByEventID(ctx, 2)
	if err != nil || fresh == nil || fresh.APIKeyState != ports.StateMapped || fresh.APIKeyID == nil || *fresh.APIKeyID != "key-b" {
		t.Fatalf("new backlog projection = %+v, err = %v", fresh, err)
	}
}

// When every archived raw event has been deleted, the retained projections are
// still valid evidence under the new revision if they remain compatible with
// the current bindings; recovery must verify them and finish.
func TestArchiveRecoveryWithAllRawDeleted(t *testing.T) {
	db, repo := setupTestDB(t)
	hash := sha256Hex("all-deleted-key")
	insertTestAPIKeyIdentity(t, db, "key-stable")
	insertTestAPIKeyBinding(t, db, "key-stable", "rt-1", hash, 100, nil)
	first := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "all-del-1", reqID: "req-1", ts: 200, keyHash: hash})
	second := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "all-del-2", reqID: "req-2", ts: 250, keyHash: hash})
	insertArchiveRefs(t, db, "run-all", "seg-all",
		archiveTestEvent{id: 1, hash: "all-del-1", ts: 200, keyHash: hash, deleted: true},
		archiveTestEvent{id: 2, hash: "all-del-2", ts: 250, keyHash: hash, deleted: true},
	)
	// Touch a binding to advance the revision without changing these events.
	insertTestAPIKeyIdentity(t, db, "key-other")
	insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("other-key"), 900, nil)

	catchUpUntilSettled(t, repo, 1000)
	state := stateSnapshot(t, repo)
	if state.Status != "ready" || state.LastProcessedEventID != 2 {
		t.Fatalf("state after all-raw-deleted recovery = %+v", state)
	}
	requireProjectionIntact(t, repo, first)
	requireProjectionIntact(t, repo, second)
	var count int
	if err := db.QueryRow(`select count(*) from usage_events`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("raw usage events were recreated: count=%d err=%v", count, err)
	}
}

// Non-contiguous raw deletion (events 1 and 3 archived, event 2 retained) must
// verify each deleted ref against its retained projection, then replay the
// retained rows under the new bindings.
func TestArchiveRecoveryNonContiguousDeletedRaws(t *testing.T) {
	db, repo := setupTestDB(t)
	hash := sha256Hex("gap-key")
	insertTestAPIKeyIdentity(t, db, "key-gap")
	insertTestAPIKeyBinding(t, db, "key-gap", "rt-1", hash, 100, nil)
	one := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "gap-1", reqID: "req-1", ts: 200, keyHash: hash})
	two := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "gap-2", reqID: "req-2", ts: 300, keyHash: hash})
	three := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 3, hash: "gap-3", reqID: "req-3", ts: 400, keyHash: hash})
	insertArchiveRefs(t, db, "run-gap", "seg-gap",
		archiveTestEvent{id: 1, hash: "gap-1", ts: 200, keyHash: hash, deleted: true},
		archiveTestEvent{id: 3, hash: "gap-3", ts: 400, keyHash: hash, deleted: true},
	)
	// Advance the revision; retained event 2 still maps under the old binding.
	insertTestAPIKeyIdentity(t, db, "key-new")
	insertTestAPIKeyBinding(t, db, "key-new", "rt-2", sha256Hex("gap-new-key"), 500, nil)

	catchUpUntilSettled(t, repo, 600)
	state := stateSnapshot(t, repo)
	if state.Status != "ready" || state.LastProcessedEventID != 3 {
		t.Fatalf("state after non-contiguous recovery = %+v", state)
	}
	requireProjectionIntact(t, repo, one)
	requireProjectionIntact(t, repo, three)
	requireProjectionIntact(t, repo, two)
	var rawCount int
	if err := db.QueryRow(`select count(*) from usage_events`).Scan(&rawCount); err != nil || rawCount != 1 {
		t.Fatalf("retained raw rows = %d, err = %v", rawCount, err)
	}
}

// A historical projection that shares a source hash with a binding created
// later must not be adopted by the new binding before the timestamp range
// changes its mapping: it stays stale/unknown until the raw row is replayed.
func TestArchiveRecoveryHistoricalSameHashNotClaimedBeforeReplay(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("same-hash-key")
	// The event predates the first binding: it maps to unknown under the
	// current bindings, while a later binding for the same hash claims only
	// later events.
	insertTestUsageEvent(t, db, 1, "same-hash-1", "req-1", 50, hash, "{}")
	insertTestUsageEvent(t, db, 2, "same-hash-2", "req-2", 400, hash, "{}")
	catchUpUntilSettled(t, repo, 100)
	before, err := repo.GetProjectionByEventID(ctx, 1)
	if err != nil || before == nil || before.APIKeyState != ports.StateUnknown || before.APIKeyID != nil {
		t.Fatalf("historical projection before bindings = %+v, err = %v", before, err)
	}
	insertTestAPIKeyIdentity(t, db, "key-late")
	insertTestAPIKeyBinding(t, db, "key-late", "rt-1", hash, 300, nil)
	catchUpUntilSettled(t, repo, 500)

	// Event 2 is inside the new binding's range and becomes mapped.
	mapped, err := repo.GetProjectionByEventID(ctx, 2)
	if err != nil || mapped == nil || mapped.APIKeyState != ports.StateMapped || mapped.APIKeyID == nil || *mapped.APIKeyID != "key-late" {
		t.Fatalf("later event projection = %+v, err = %v", mapped, err)
	}
	// Event 1 was already projected before the binding existed; replay must not
	// resurrect the historical row as mapped for the new canonical ID.
	historical, err := repo.GetProjectionByEventID(ctx, 1)
	if err != nil || historical == nil || historical.APIKeyState == ports.StateMapped || historical.APIKeyID != nil {
		t.Fatalf("historical same-hash event claimed by new binding: %+v, err = %v", historical, err)
	}
}

// Retained raw history is replayable during archive recovery: after a binding
// change, archived deleted rows stay intact while retained raw rows are
// re-projected under the new bindings.
func TestArchiveRecoveryRetainedRawHistoryReplays(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	archivedHash := sha256Hex("archived-stable-key")
	retainedHash := sha256Hex("retained-key")
	insertTestAPIKeyIdentity(t, db, "key-archived")
	insertTestAPIKeyBinding(t, db, "key-archived", "rt-1", archivedHash, 100, nil)
	insertTestAPIKeyIdentity(t, db, "key-old")
	insertTestAPIKeyBinding(t, db, "key-old", "rt-1", retainedHash, 100, nil)
	archived := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "arch-1", reqID: "req-1", ts: 150, keyHash: archivedHash})
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "ret-2", reqID: "req-2", ts: 200, keyHash: retainedHash})

	// Delete event 1 via archive while keeping event 2 as retained raw history.
	insertArchiveRefs(t, db, "run-retained", "seg-retained",
		archiveTestEvent{id: 1, hash: "arch-1", ts: 150, keyHash: archivedHash, deleted: true},
	)

	// Retire key-old before event 2's timestamp and introduce a new key for later
	// traffic; event 2 must re-project to stale while event 3 maps to key-new.
	if _, err := db.Exec(`update gateway_api_key_source_bindings set retired_at_ms = 180 where api_key_hash = ?`, retainedHash); err != nil {
		t.Fatal(err)
	}
	insertTestAPIKeyIdentity(t, db, "key-new")
	insertTestAPIKeyBinding(t, db, "key-new", "rt-2", retainedHash, 400, nil)
	insertTestUsageEvent(t, db, 3, "ret-3", "req-3", 500, retainedHash, "{}")

	catchUpUntilSettled(t, repo, 600)
	requireProjectionIntact(t, repo, archived)
	after, err := repo.GetProjectionByEventID(ctx, 2)
	if err != nil || after == nil || after.APIKeyState != ports.StateStale || after.APIKeyID != nil {
		t.Fatalf("retained event 2 projection after replay = %+v, err = %v", after, err)
	}
	third, err := repo.GetProjectionByEventID(ctx, 3)
	if err != nil || third == nil || third.APIKeyState != ports.StateMapped || third.APIKeyID == nil || *third.APIKeyID != "key-new" {
		t.Fatalf("event 3 projection = %+v, err = %v", third, err)
	}
}

// An archived projection that no longer matches the current binding (the
// canonical ID changed or the credential mapping is incompatible) must fail
// closed with archive-evidence error without touching the old checkpoint.
func TestArchiveRecoveryRejectsIncompatibleBindings(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(t *testing.T, db *sql.DB, hash string)
		wantErr string
	}{
		{
			name: "incompatible key binding",
			mutate: func(t *testing.T, db *sql.DB, hash string) {
				t.Helper()
				// The same source hash now belongs to a different canonical ID
				// over the archived event's timestamp.
				if _, err := db.Exec(`update gateway_api_key_source_bindings set retired_at_ms = 150 where api_key_hash = ?`, hash); err != nil {
					t.Fatal(err)
				}
				insertTestAPIKeyIdentity(t, db, "key-replacement")
				insertTestAPIKeyBinding(t, db, "key-replacement", "rt-2", hash, 160, nil)
			},
			wantErr: "archived_key_mapping_changed",
		},
		{
			name: "incompatible credential binding",
			mutate: func(t *testing.T, db *sql.DB, _ string) {
				t.Helper()
				if _, err := db.Exec(`update gateway_credential_source_bindings set retired_at_ms = 150 where source_auth_id = 'archived-auth'`); err != nil {
					t.Fatal(err)
				}
				insertTestCredentialIdentity(t, db, "cred-replacement")
				insertTestCredentialBinding(t, db, "cred-replacement", "rt-2", "archived-auth", 160, nil)
			},
			wantErr: "archived_credential_mapping_changed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, repo := setupTestDB(t)
			ctx := context.Background()
			hash := sha256Hex("incompatible-key")
			insertTestAPIKeyIdentity(t, db, "key-stable")
			insertTestAPIKeyBinding(t, db, "key-stable", "rt-1", hash, 100, nil)
			insertTestCredentialIdentity(t, db, "cred-stable")
			insertTestCredentialBinding(t, db, "cred-stable", "rt-1", "archived-auth", 100, nil)
			archived := seedProjectedEvent(t, db, repo, archiveTestEvent{
				id: 1, hash: "incompat-1", reqID: "req-1", ts: 200, keyHash: hash,
				raw: `{"auth_id":"archived-auth"}`,
			})
			insertArchiveRefs(t, db, "run-incompat", "seg-incompat",
				archiveTestEvent{id: 1, hash: "incompat-1", ts: 200, keyHash: hash, deleted: true},
			)
			tc.mutate(t, db, hash)
			before := stateSnapshot(t, repo)

			var lastErr error
			for i := 0; i < 10; i++ {
				_, lastErr = repo.CatchUp(ctx, 1, 500+int64(i))
				if lastErr != nil {
					break
				}
			}
			if lastErr == nil || !strings.Contains(lastErr.Error(), tc.wantErr) {
				t.Fatalf("CatchUp error = %v, want %q", lastErr, tc.wantErr)
			}
			after := stateSnapshot(t, repo)
			if after.LastProcessedEventID != before.LastProcessedEventID || after.Status == "ready" {
				t.Fatalf("failed recovery advanced checkpoint: before=%+v after=%+v", before, after)
			}
			requireProjectionIntact(t, repo, archived)
		})
	}
}

// Missing projection rows and corrupted projection content for a deleted raw
// event must both fail closed: the archived evidence cannot be reconstructed
// and the checkpoint must not move.
func TestArchiveRecoveryRejectsMissingOrCorruptedProjection(t *testing.T) {
	t.Run("missing projection row", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()
		hash := sha256Hex("missing-proj-key")
		insertTestAPIKeyIdentity(t, db, "key-missing")
		insertTestAPIKeyBinding(t, db, "key-missing", "rt-1", hash, 100, nil)
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "missing-1", reqID: "req-1", ts: 200, keyHash: hash})
		insertArchiveRefs(t, db, "run-missing", "seg-missing",
			archiveTestEvent{id: 1, hash: "missing-1", ts: 200, keyHash: hash, deleted: true},
		)
		if _, err := db.Exec(`delete from gateway_usage_identity_projection_v1 where usage_event_id = 1`); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-other")
		insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("other"), 400, nil)

		before := stateSnapshot(t, repo)
		_, err := repo.CatchUp(ctx, 1, 500)
		if err == nil || !strings.Contains(err.Error(), "archived_projection_missing_or_mismatched") || !errors.Is(err, ports.ErrArchiveEvidence) {
			t.Fatalf("missing projection error = %v", err)
		}
		after := stateSnapshot(t, repo)
		if after.LastProcessedEventID != before.LastProcessedEventID || after.Status == "ready" {
			t.Fatalf("missing projection advanced checkpoint: before=%+v after=%+v", before, after)
		}
	})

	t.Run("tampered archived projection content", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()
		hash := sha256Hex("corrupt-proj-key")
		insertTestAPIKeyIdentity(t, db, "key-corrupt")
		insertTestAPIKeyBinding(t, db, "key-corrupt", "rt-1", hash, 100, nil)
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "corrupt-1", reqID: "req-1", ts: 200, keyHash: hash})
		insertArchiveRefs(t, db, "run-corrupt", "seg-corrupt",
			archiveTestEvent{id: 1, hash: "corrupt-1", ts: 200, keyHash: hash, deleted: true},
		)
		if _, err := db.Exec(`update gateway_usage_identity_projection_v1 set api_key_id = 'tampered' where usage_event_id = 1`); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-other")
		insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("other"), 400, nil)

		before := stateSnapshot(t, repo)
		var err error
		for i := range 10 {
			var res ports.CatchUpResult
			res, err = repo.CatchUp(ctx, 1, 500+int64(i))
			if err != nil || !res.Pending {
				break
			}
		}
		if err == nil || !strings.Contains(err.Error(), "archived_key_mapping_changed") || !errors.Is(err, ports.ErrArchiveEvidence) {
			t.Fatalf("tampered archived projection error = %v", err)
		}
		after := stateSnapshot(t, repo)
		if after.LastProcessedEventID != before.LastProcessedEventID || after.Status == "ready" {
			t.Fatalf("tampered archived projection advanced checkpoint: before=%+v after=%+v", before, after)
		}
	})

	t.Run("corrupted retained projection content", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()
		hash := sha256Hex("corrupt-ret-key")
		insertTestAPIKeyIdentity(t, db, "key-corrupt-ret")
		insertTestAPIKeyBinding(t, db, "key-corrupt-ret", "rt-1", hash, 100, nil)
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "corrupt-r1", reqID: "req-1", ts: 200, keyHash: hash})
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "corrupt-r2", reqID: "req-2", ts: 250, keyHash: hash})
		insertArchiveRefs(t, db, "run-corrupt-ret", "seg-corrupt-ret",
			archiveTestEvent{id: 1, hash: "corrupt-r1", ts: 200, keyHash: hash, deleted: true},
		)
		if _, err := db.Exec(`update gateway_usage_identity_projection_v1 set event_hash = 'tampered-hash' where usage_event_id = 2`); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-other")
		insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("other"), 400, nil)

		before := stateSnapshot(t, repo)
		var err error
		for i := range 10 {
			var res ports.CatchUpResult
			res, err = repo.CatchUp(ctx, 1, 500+int64(i))
			if err != nil || !res.Pending {
				break
			}
		}
		if err == nil || !strings.Contains(err.Error(), "retained_projection_mismatch") || !errors.Is(err, ports.ErrArchiveEvidence) {
			t.Fatalf("corrupted retained projection error = %v", err)
		}
		after := stateSnapshot(t, repo)
		if after.LastProcessedEventID != before.LastProcessedEventID || after.Status == "ready" {
			t.Fatalf("corrupted retained projection advanced checkpoint: before=%+v after=%+v", before, after)
		}
	})
}

// A binding revision below the checkpoint's revision (for example after an
// administrative reset to -1) must fail closed instead of replaying or
// adopting archived rows.
func TestArchiveRecoveryRejectsRevisionRegression(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("regressed-key")
	insertTestAPIKeyIdentity(t, db, "key-regressed")
	insertTestAPIKeyBinding(t, db, "key-regressed", "rt-1", hash, 100, nil)
	archived := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "regressed-1", reqID: "req-1", ts: 200, keyHash: hash})
	insertArchiveRefs(t, db, "run-regressed", "seg-regressed",
		archiveTestEvent{id: 1, hash: "regressed-1", ts: 200, keyHash: hash, deleted: true},
	)
	if _, err := db.Exec(`update gateway_source_binding_revision set revision = -1 where id = 1`); err != nil {
		t.Fatal(err)
	}
	before := stateSnapshot(t, repo)
	_, err := repo.CatchUp(ctx, 1, 500)
	if err == nil || !strings.Contains(err.Error(), "revision regressed") {
		t.Fatalf("revision regression error = %v", err)
	}
	after := stateSnapshot(t, repo)
	if after.LastProcessedEventID != before.LastProcessedEventID || after.Status == "ready" {
		t.Fatalf("revision regression advanced checkpoint: before=%+v after=%+v", before, after)
	}
	requireProjectionIntact(t, repo, archived)
}

// A cancellation during an unfinished recovery page must not advance the
// checkpoint, and a restarted repository must repeat verification and finish
// the same recovery without re-creating deleted raw rows.
func TestArchiveRecoveryCancelAndRestartResumes(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("cancel-restart-key")
	insertTestAPIKeyIdentity(t, db, "key-cancel")
	insertTestAPIKeyBinding(t, db, "key-cancel", "rt-1", hash, 100, nil)
	first := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "cancel-1", reqID: "req-1", ts: 200, keyHash: hash})
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "cancel-2", reqID: "req-2", ts: 300, keyHash: hash})
	insertArchiveRefs(t, db, "run-cancel", "seg-cancel",
		archiveTestEvent{id: 1, hash: "cancel-1", ts: 200, keyHash: hash, deleted: true},
		archiveTestEvent{id: 2, hash: "cancel-2", ts: 300, keyHash: hash, deleted: true},
	)
	insertTestAPIKeyIdentity(t, db, "key-other")
	insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("other"), 500, nil)
	before := stateSnapshot(t, repo)

	// One page (limit 1) enters the recovery flow without publishing the
	// checkpoint; then cancellation must be observed on the next call.
	page, err := repo.CatchUp(ctx, 1, 600)
	if err != nil || !page.Pending {
		t.Fatalf("first recovery page = %+v, err = %v", page, err)
	}
	mid := stateSnapshot(t, repo)
	if mid.LastProcessedEventID != before.LastProcessedEventID {
		t.Fatalf("unfinished page advanced checkpoint: before=%+v mid=%+v", before, mid)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := repo.CatchUp(canceledCtx, 1, 601); err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled CatchUp error = %v, want context.Canceled", err)
	}

	restarted := New(db)
	catchUpUntilSettled(t, restarted, 700)
	after := stateSnapshot(t, restarted)
	if after.Status != "ready" || after.LastProcessedEventID != 2 {
		t.Fatalf("state after restart = %+v", after)
	}
	requireProjectionIntact(t, restarted, first)
	var count int
	if err := db.QueryRow(`select count(*) from usage_events`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("deleted raw rows recreated after restart: count=%d err=%v", count, err)
	}
}

// While a preserved recovery is in progress, a binding revision change must
// invalidate the in-memory progress: the next page re-verifies against the new
// revision and the checkpoint only advances once that revision is proven.
func TestArchiveRecoveryRevisionChangeMidRecovery(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("mid-revision-key")
	insertTestAPIKeyIdentity(t, db, "key-mid")
	insertTestAPIKeyBinding(t, db, "key-mid", "rt-1", hash, 100, nil)
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "mid-1", reqID: "req-1", ts: 200, keyHash: hash})
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "mid-2", reqID: "req-2", ts: 300, keyHash: hash})
	insertArchiveRefs(t, db, "run-mid", "seg-mid",
		archiveTestEvent{id: 1, hash: "mid-1", ts: 200, keyHash: hash, deleted: true},
		archiveTestEvent{id: 2, hash: "mid-2", ts: 300, keyHash: hash, deleted: true},
	)
	insertTestAPIKeyIdentity(t, db, "key-second")
	insertTestAPIKeyBinding(t, db, "key-second", "rt-2", sha256Hex("second"), 500, nil)
	before := stateSnapshot(t, repo)

	// First page starts recovery at the current revision.
	if page, err := repo.CatchUp(ctx, 1, 600); err != nil || !page.Pending {
		t.Fatalf("first page = %+v, err = %v", page, err)
	}
	mid := stateSnapshot(t, repo)
	if mid.LastProcessedEventID != before.LastProcessedEventID {
		t.Fatalf("first page advanced checkpoint: before=%+v mid=%+v", before, mid)
	}

	// Another binding change invalidates the in-flight recovery progress.
	insertTestAPIKeyIdentity(t, db, "key-third")
	insertTestAPIKeyBinding(t, db, "key-third", "rt-3", sha256Hex("third"), 700, nil)
	// The next page must notice the revision change instead of continuing
	// with the old cursor; nothing may be published until the new revision is
	// proven and replayed.
	if page, err := repo.CatchUp(ctx, 1, 800); err != nil || !page.Pending {
		t.Fatalf("page after revision change = %+v, err = %v", page, err)
	}
	stillMid := stateSnapshot(t, repo)
	if stillMid.LastProcessedEventID != before.LastProcessedEventID {
		t.Fatalf("page after revision change advanced checkpoint: before=%+v after=%+v", before, stillMid)
	}

	catchUpUntilSettled(t, repo, 900)
	after := stateSnapshot(t, repo)
	if after.Status != "ready" || after.LastProcessedEventID != 2 {
		t.Fatalf("state after mid-recovery revision change = %+v", after)
	}
	var stored int64
	if err := db.QueryRow(`select binding_revision from gateway_usage_identity_projection_state where state_name = ?`, StateName).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var current int64
	if err := db.QueryRow(`select revision from gateway_source_binding_revision where id = 1`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if stored != current {
		t.Fatalf("published revision = %d, current = %d", stored, current)
	}
}

// Reset must keep refusing archived raw deletion and leave both projections
// and the checkpoint untouched when source inspection fails.
func TestResetPreservesCheckpointOnArchiveInspectionFailure(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("reset-inspection-key")
	insertTestAPIKeyIdentity(t, db, "key-reset")
	insertTestAPIKeyBinding(t, db, "key-reset", "rt-1", hash, 100, nil)
	projected := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "reset-1", reqID: "req-1", ts: 200, keyHash: hash})
	insertArchiveRefs(t, db, "run-reset", "seg-reset",
		archiveTestEvent{id: 1, hash: "reset-1", ts: 200, keyHash: hash, deleted: true},
	)
	before := stateSnapshot(t, repo)
	if err := repo.Reset(ctx); err == nil || !strings.Contains(err.Error(), "complete identity evidence") {
		t.Fatalf("reset with archived raw deletion error = %v", err)
	}
	after := stateSnapshot(t, repo)
	if after.LastProcessedEventID != before.LastProcessedEventID || after.Status != before.Status {
		t.Fatalf("rejected reset changed checkpoint: before=%+v after=%+v", before, after)
	}
	requireProjectionIntact(t, repo, projected)

	// Inspection failures (missing source metadata column) also leave state
	// and projections intact.
	if _, err := db.Exec(`alter table usage_archive_event_refs rename column raw_deleted_at_ms to unavailable_deleted_at_ms`); err != nil {
		t.Fatal(err)
	}
	if err := repo.Reset(ctx); err == nil {
		t.Fatal("reset swallowed source inspection failure")
	}
	afterInspect := stateSnapshot(t, repo)
	if afterInspect.LastProcessedEventID != before.LastProcessedEventID || afterInspect.Status != before.Status {
		t.Fatalf("reset after inspection failure changed checkpoint: before=%+v after=%+v", before, afterInspect)
	}
	requireProjectionIntact(t, repo, projected)
}

// An uninitialized checkpoint (binding_revision=-1, last_processed_event_id=0)
// cannot be auto-promoted when historical raw rows are already deleted.
func TestArchiveRecoveryRejectsUninitializedCheckpoint(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("uninit-key")
	insertTestAPIKeyIdentity(t, db, "key-uninit")
	insertTestAPIKeyBinding(t, db, "key-uninit", "rt-1", hash, 100, nil)
	insertArchiveRefs(t, db, "run-uninit", "seg-uninit",
		archiveTestEvent{id: 1, hash: "uninit-1", ts: 200, keyHash: hash, deleted: true},
	)

	before := stateSnapshot(t, repo)
	_, err := repo.CatchUp(ctx, 10, 500)
	if err == nil || !errors.Is(err, ports.ErrArchiveEvidence) {
		t.Fatalf("uninitialized checkpoint error = %v, want ErrArchiveEvidence", err)
	}
	after := stateSnapshot(t, repo)
	if after.Status == "ready" || after.LastProcessedEventID != before.LastProcessedEventID {
		t.Fatalf("uninitialized checkpoint advanced: before=%+v after=%+v", before, after)
	}
}

// Events inserted after archive recovery froze its target must cause recovery
// finalization to transition to backfilling (with the new revision published)
// and then be picked up by normal incremental CatchUp to reach ready.
func TestArchiveRecoveryNewEventsArrivingMidRecoveryCatchUp(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hashA := sha256Hex("arriving-key-a")
	hashB := sha256Hex("arriving-key-b")
	insertTestAPIKeyIdentity(t, db, "key-a")
	insertTestAPIKeyBinding(t, db, "key-a", "rt-1", hashA, 100, nil)
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "arr-1", reqID: "req-1", ts: 200, keyHash: hashA})
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "arr-2", reqID: "req-2", ts: 250, keyHash: hashA})
	insertArchiveRefs(t, db, "run-arr", "seg-arr",
		archiveTestEvent{id: 1, hash: "arr-1", ts: 200, keyHash: hashA, deleted: true},
	)

	// Add key-b to trigger preserved archive recovery; freeze target=2 on page 1.
	insertTestAPIKeyIdentity(t, db, "key-b")
	insertTestAPIKeyBinding(t, db, "key-b", "rt-1", hashB, 400, nil)
	first, err := repo.CatchUp(ctx, 1, 450)
	if err != nil || !first.Pending || first.TargetEventID != 2 {
		t.Fatalf("first recovery page = %+v, err = %v", first, err)
	}

	// While recovery is still running, a new event arrives beyond target=2.
	insertTestUsageEvent(t, db, 3, "arr-3", "req-3", 500, hashB, "{}")

	// Drive until the recovery finishes its frozen target (Rebuilt=true); it must
	// remain Pending with status=backfilling because event 3 is beyond target=2.
	sawBackfilling := false
	for i := range 20 {
		res, err := repo.CatchUp(ctx, 1, 550+int64(i))
		if err != nil {
			t.Fatalf("CatchUp step %d: %v", i, err)
		}
		if res.Rebuilt {
			sawBackfilling = true
			if !res.Pending || res.LastProcessedEventID != 2 {
				t.Fatalf("finalized recovery with newer event = %+v, want Pending=true LastProcessed=2", res)
			}
			mid := stateSnapshot(t, repo)
			if mid.Status != "backfilling" || mid.TargetEventID != 3 {
				t.Fatalf("mid state after recovery finalization = %+v, want backfilling target=3", mid)
			}
			break
		}
	}
	if !sawBackfilling {
		t.Fatal("did not observe recovery finalization transitioning to backfilling")
	}

	// Next incremental CatchUp picks up event 3 and reaches ready.
	catchUpUntilSettled(t, repo, 700)
	final := stateSnapshot(t, repo)
	if final.Status != "ready" || final.LastProcessedEventID != 3 || final.ProcessedEvents != 3 {
		t.Fatalf("final state = %+v, want ready last=3 processed=3", final)
	}
	p3, err := repo.GetProjectionByEventID(ctx, 3)
	if err != nil || p3 == nil || p3.APIKeyState != ports.StateMapped || p3.APIKeyID == nil || *p3.APIKeyID != "key-b" {
		t.Fatalf("new event 3 projection = %+v, err = %v", p3, err)
	}
}

// Passive credential discovery after an archived event carrying its auth_id
// must preserve the archived unknown row and continue forward attribution.
func TestArchiveRecoveryCredentialUnknownBoundLaterSucceeds(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	keyHash := sha256Hex("cred-late-key")
	insertTestAPIKeyIdentity(t, db, "key-cred-late")
	insertTestAPIKeyBinding(t, db, "key-cred-late", "rt-1", keyHash, 100, nil)

	archived := seedProjectedEvent(t, db, repo, archiveTestEvent{
		id: 1, hash: "cred-early-1", reqID: "req-1", ts: 200, keyHash: keyHash, raw: `{"auth_id":"auth-late"}`,
	})
	if archived.CredentialState != ports.StateUnknown || archived.CredentialID != nil || archived.CredentialSourceAuthID != "auth-late" {
		t.Fatalf("archived pre-bind credential = %+v, want unknown with auth-late", archived)
	}
	insertArchiveRefs(t, db, "run-cred-late", "seg-cred-late",
		archiveTestEvent{id: 1, hash: "cred-early-1", ts: 200, keyHash: keyHash, deleted: true},
	)

	// Credential is later discovered/bound at ts=500 (strictly after archived event ts=200).
	insertTestCredentialIdentity(t, db, "cred-late")
	insertTestCredentialBinding(t, db, "cred-late", "rt-1", "auth-late", 500, nil)
	insertTestUsageEvent(t, db, 2, "cred-post-2", "req-2", 600, keyHash, `{"auth_id":"auth-late"}`)

	catchUpUntilSettled(t, repo, 700)
	requireProjectionIntact(t, repo, archived)
	post, err := repo.GetProjectionByEventID(ctx, 2)
	if err != nil || post == nil || post.CredentialState != ports.StateMapped || post.CredentialID == nil || *post.CredentialID != "cred-late" {
		t.Fatalf("post-bind credential projection = %+v, err = %v", post, err)
	}
}

// Multi-batch non-archive binding rebuilds must keep the old binding_revision
// persisted until the final batch finishes so readers never mix revisions.
func TestNonArchiveMultiBatchRebuildKeepsOldRevisionUntilFinalBatch(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("non-archive-rebuild")
	insertTestAPIKeyIdentity(t, db, "key-old")
	insertTestAPIKeyBinding(t, db, "key-old", "rt-1", hash, 100, nil)
	insertTestUsageEvent(t, db, 1, "na-1", "req-1", 200, hash, "{}")
	insertTestUsageEvent(t, db, 2, "na-2", "req-2", 300, hash, "{}")
	if _, err := repo.CatchUp(ctx, 10, 350); err != nil {
		t.Fatal(err)
	}
	revBefore := currentProjectionBindingRevision(t, db)

	// Retire key-old before event 2 so rev+1 changes event 2's mapping.
	if _, err := db.Exec(`update gateway_api_key_source_bindings set retired_at_ms = 250 where api_key_hash = ?`, hash); err != nil {
		t.Fatal(err)
	}
	srcRev := currentSourceBindingRevision(t, db)
	if srcRev <= revBefore {
		t.Fatalf("source revision did not advance: before=%d source=%d", revBefore, srcRev)
	}

	// Batch 1 (limit=1) rebuilds event 1 only; binding_revision in DB must remain revBefore.
	first, err := repo.CatchUp(ctx, 1, 400)
	if err != nil || !first.Pending || !first.Rebuilt || first.Processed != 1 {
		t.Fatalf("batch 1 = %+v, err = %v", first, err)
	}
	midRev := currentProjectionBindingRevision(t, db)
	midState := stateSnapshot(t, repo)
	if midRev != revBefore || midState.Status != "backfilling" {
		t.Fatalf("mid-rebuild published new revision early: rev=%d (want %d) state=%+v", midRev, revBefore, midState)
	}

	// Batch 2 finishes the rebuild and publishes srcRev.
	second, err := repo.CatchUp(ctx, 1, 401)
	if err != nil || second.Pending || !second.Rebuilt || second.Processed != 1 {
		t.Fatalf("batch 2 = %+v, err = %v", second, err)
	}
	finalRev := currentProjectionBindingRevision(t, db)
	finalState := stateSnapshot(t, repo)
	if finalRev != srcRev || finalState.Status != "ready" {
		t.Fatalf("final rebuild state: rev=%d (want %d) state=%+v", finalRev, srcRev, finalState)
	}
	p2, err := repo.GetProjectionByEventID(ctx, 2)
	if err != nil || p2 == nil || p2.APIKeyState != ports.StateStale || p2.APIKeyID != nil {
		t.Fatalf("rebuilt event 2 = %+v, err = %v", p2, err)
	}
}

// Page 1 of archive evidence verification must not skip boundary keys (event_hash=”).
func TestArchiveRecoveryRejectsCorruptedBoundaryArchiveRef(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("boundary-key")
	insertTestAPIKeyIdentity(t, db, "key-boundary")
	insertTestAPIKeyBinding(t, db, "key-boundary", "rt-1", hash, 100, nil)
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "valid-1", reqID: "req-1", ts: 200, keyHash: hash})
	insertArchiveRefs(t, db, "run-bound", "seg-bound",
		archiveTestEvent{id: 1, hash: "valid-1", ts: 200, keyHash: hash, deleted: true},
	)
	// Inject a corrupted deleted archive ref with empty event_hash (boundary key).
	if _, err := db.Exec(`insert into usage_event_identity_ledger(event_hash, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms)
		values('', 250, 0, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into usage_archive_event_refs(event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
		values('', 'run-bound', 1, 99, 250, 1, 2)`); err != nil {
		t.Fatal(err)
	}
	insertTestAPIKeyIdentity(t, db, "key-other")
	insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("boundary-other"), 400, nil)

	_, err := repo.CatchUp(ctx, 10, 500)
	if err == nil || !errors.Is(err, ports.ErrArchiveEvidence) {
		t.Fatalf("empty event_hash archive ref error = %v, want ErrArchiveEvidence", err)
	}
}

func currentProjectionBindingRevision(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var rev int64
	if err := db.QueryRow(`select binding_revision from gateway_usage_identity_projection_state where state_name = ?`, StateName).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	return rev
}

func currentSourceBindingRevision(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var rev int64
	if err := db.QueryRow(`select revision from gateway_source_binding_revision where id = 1`).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	return rev
}

// Multi-page verification starting from status=error must keep error/last_error
// intact until verification completes and enters replay or finalization.
func TestArchiveRecoveryPreservesErrorStateDuringMultiPageVerification(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("err-stable-key")
	insertTestAPIKeyIdentity(t, db, "key-err-stable")
	insertTestAPIKeyBinding(t, db, "key-err-stable", "rt-1", hash, 100, nil)
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "err-1", reqID: "req-1", ts: 200, keyHash: hash})
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "err-2", reqID: "req-2", ts: 250, keyHash: hash})
	insertArchiveRefs(t, db, "run-err-stable", "seg-err-stable",
		archiveTestEvent{id: 1, hash: "err-1", ts: 200, keyHash: hash, deleted: true},
		archiveTestEvent{id: 2, hash: "err-2", ts: 250, keyHash: hash, deleted: true},
	)
	// Tamper event 2's projection so verification will fail on a later page.
	if _, err := db.Exec(`update gateway_usage_identity_projection_v1 set api_key_id = 'tampered' where usage_event_id = 2`); err != nil {
		t.Fatal(err)
	}
	insertTestAPIKeyIdentity(t, db, "key-other")
	insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("err-stable-other"), 400, nil)
	if err := repo.RecordFailure(ctx, errors.New("persisted archive conflict"), 450); err != nil {
		t.Fatal(err)
	}

	// Page 1 verifies ref 1 only (still in verifyArchive); status=error and last_error must not flap.
	res, err := repo.CatchUp(ctx, 1, 500)
	if err != nil || !res.Pending {
		t.Fatalf("verification page 1 = %+v, err = %v", res, err)
	}
	mid := stateSnapshot(t, repo)
	if mid.Status != "error" || mid.LastError != "persisted archive conflict" {
		t.Fatalf("multi-page verification flapped error state: %+v", mid)
	}
}

// Sparse pagination across mixed undeleted and deleted archive refs must
// verify deleted refs and still replay retained raw events whose refs are undeleted.
func TestArchiveRecoveryMixedUndeletedAndDeletedRefsAcrossPages(t *testing.T) {
	db, repo := setupTestDB(t)
	hash := sha256Hex("mixed-refs-key")
	insertTestAPIKeyIdentity(t, db, "key-mixed")
	insertTestAPIKeyBinding(t, db, "key-mixed", "rt-1", hash, 100, nil)
	archived := seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "mix-1", reqID: "req-1", ts: 200, keyHash: hash})
	seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "mix-2", reqID: "req-2", ts: 300, keyHash: hash})
	insertArchiveRefs(t, db, "run-mix", "seg-mix",
		archiveTestEvent{id: 1, hash: "mix-1", ts: 200, keyHash: hash, deleted: true},
		archiveTestEvent{id: 2, hash: "mix-2", ts: 300, keyHash: hash, deleted: false, ledger: true},
	)

	insertTestAPIKeyIdentity(t, db, "key-extra")
	insertTestAPIKeyBinding(t, db, "key-extra", "rt-2", sha256Hex("mixed-extra"), 400, nil)
	insertTestUsageEvent(t, db, 3, "mix-3", "req-3", 500, sha256Hex("mixed-extra"), "{}")

	catchUpUntilSettled(t, repo, 600)
	requireProjectionIntact(t, repo, archived)
	final := stateSnapshot(t, repo)
	if final.Status != "ready" || final.LastProcessedEventID != 3 || final.ProcessedEvents != 3 {
		t.Fatalf("final state = %+v, want ready last=3 processed=3", final)
	}
}

// Reverse bijection & evidence integrity negative cases: orphan projection,
// beyond-checkpoint deleted projection, attached ledger, and lingering raw row.
func TestArchiveRecoveryRejectsBijectionAndLedgerMismatches(t *testing.T) {
	t.Run("orphan_projection_without_deleted_ref", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()
		hash := sha256Hex("orphan-key")
		insertTestAPIKeyIdentity(t, db, "key-orphan")
		insertTestAPIKeyBinding(t, db, "key-orphan", "rt-1", hash, 100, nil)
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "orph-1", reqID: "req-1", ts: 200, keyHash: hash})
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "orph-2", reqID: "req-2", ts: 250, keyHash: hash})
		insertArchiveRefs(t, db, "run-orph", "seg-orph",
			archiveTestEvent{id: 1, hash: "orph-1", ts: 200, keyHash: hash, deleted: true},
		)
		// Delete event 2 raw row directly without archive ref -> orphan projection.
		if _, err := db.Exec(`delete from usage_events where id = 2`); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-other")
		insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("orphan-other"), 400, nil)

		_, err := repo.CatchUp(ctx, 10, 500)
		if err == nil || !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "archive_evidence_missing") {
			t.Fatalf("orphan projection error = %v, want archive_evidence_missing", err)
		}
	})

	t.Run("deleted_projection_beyond_checkpoint", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()
		hash := sha256Hex("beyond-key")
		insertTestAPIKeyIdentity(t, db, "key-beyond")
		insertTestAPIKeyBinding(t, db, "key-beyond", "rt-1", hash, 100, nil)
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "bey-1", reqID: "req-1", ts: 200, keyHash: hash})
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 2, hash: "bey-2", reqID: "req-2", ts: 250, keyHash: hash})
		insertArchiveRefs(t, db, "run-bey", "seg-bey",
			archiveTestEvent{id: 2, hash: "bey-2", ts: 250, keyHash: hash, deleted: true},
		)
		// Roll back durable checkpoint behind deleted projection id=2.
		if _, err := db.Exec(`update gateway_usage_identity_projection_state set last_processed_event_id = 1 where state_name = ?`, StateName); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-other")
		insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("beyond-other"), 400, nil)

		_, err := repo.CatchUp(ctx, 10, 500)
		if err == nil || !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "archived_projection_beyond_checkpoint") {
			t.Fatalf("beyond-checkpoint projection error = %v, want archived_projection_beyond_checkpoint", err)
		}
	})

	t.Run("attached_ledger_raw_event_id_rejected", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()
		hash := sha256Hex("ledger-key")
		insertTestAPIKeyIdentity(t, db, "key-ledger")
		insertTestAPIKeyBinding(t, db, "key-ledger", "rt-1", hash, 100, nil)
		seedProjectedEvent(t, db, repo, archiveTestEvent{id: 1, hash: "led-1", reqID: "req-1", ts: 200, keyHash: hash})
		insertArchiveRefs(t, db, "run-led", "seg-led",
			archiveTestEvent{id: 1, hash: "led-1", ts: 200, keyHash: hash, deleted: true},
		)
		if _, err := db.Exec(`update usage_event_identity_ledger set raw_event_id = 1 where event_hash = 'led-1'`); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-other")
		insertTestAPIKeyBinding(t, db, "key-other", "rt-2", sha256Hex("ledger-other"), 400, nil)

		_, err := repo.CatchUp(ctx, 10, 500)
		if err == nil || !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "archive_evidence_mismatch") {
			t.Fatalf("attached ledger error = %v, want archive_evidence_mismatch", err)
		}
	})
}

// Non-archive fullRebuild restart and mid-rebuild revision change must converge cleanly.
func TestNonArchiveFullRebuildRestartAndRevisionChangeMidRebuild(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("full-rebuild-restart")
	insertTestAPIKeyIdentity(t, db, "key-old")
	insertTestAPIKeyBinding(t, db, "key-old", "rt-1", hash, 100, nil)
	insertTestUsageEvent(t, db, 1, "fr-1", "req-1", 200, hash, "{}")
	insertTestUsageEvent(t, db, 2, "fr-2", "req-2", 300, hash, "{}")
	if _, err := repo.CatchUp(ctx, 10, 350); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update gateway_api_key_source_bindings set retired_at_ms = 250 where api_key_hash = ?`, hash); err != nil {
		t.Fatal(err)
	}
	// Batch 1 on old repo instance, then simulate restart with a brand new repo instance.
	if res, err := repo.CatchUp(ctx, 1, 400); err != nil || !res.Pending || !res.Rebuilt {
		t.Fatalf("batch 1 = %+v, err = %v", res, err)
	}
	restarted := New(db)
	// Change binding again mid-rebuild (extend retirement to 280 so event 2 stays stale, then add key-new at 280).
	insertTestAPIKeyIdentity(t, db, "key-new")
	insertTestAPIKeyBinding(t, db, "key-new", "rt-2", hash, 280, nil)

	catchUpUntilSettled(t, restarted, 500)
	p1, err := restarted.GetProjectionByEventID(ctx, 1)
	if err != nil || p1 == nil || p1.APIKeyState != ports.StateMapped || p1.APIKeyID == nil || *p1.APIKeyID != "key-old" {
		t.Fatalf("event 1 after restarted fullRebuild = %+v, err = %v", p1, err)
	}
	p2, err := restarted.GetProjectionByEventID(ctx, 2)
	if err != nil || p2 == nil || p2.APIKeyState != ports.StateMapped || p2.APIKeyID == nil || *p2.APIKeyID != "key-new" {
		t.Fatalf("event 2 after restarted fullRebuild = %+v, err = %v", p2, err)
	}
}
