package identityprojection

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func seedUpgradedCopyInProvenance(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`insert into upgrade_operations (
		id, stage, last_forward_stage, revision, domains_done, source_kind, source_version,
		source_root, source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
		reconciliation, verification, manual_items, error_code, error_detail, created_at_ms, updated_at_ms
	) values (
		1, 'complete', 'complete', 2, '["source_copy","cpa_config"]', 'upgraded-legacy', 'v1.14.10',
		'/legacy', 'fp-before', 'fp-after', 'backup-manifest-sha',
		'{}', '{}', '[]', '', '', 1000, 1000
	)`); err != nil {
		t.Fatalf("seed upgrade_operations: %v", err)
	}
}

func sealLegacyGapForTest(t *testing.T, db *sql.DB) {
	t.Helper()
	sealed, err := sqliterepo.SealLegacyIdentityArchiveGapIfEligible(context.Background(), db, 1500)
	if err != nil {
		t.Fatalf("SealLegacyIdentityArchiveGapIfEligible: %v", err)
	}
	if !sealed {
		t.Fatal("expected legacy archive gap to seal")
	}
}

// A 1.x->v2 Full Copy-In database with pre-upgrade archived+deleted raw events
// (including one already stuck in status=error from rc.2) must bootstrap via
// the sealed legacy archive gap, project retained and new events, and settle ready.
func TestLegacyArchiveGapBootstrapFromUninitializedAndErrorState(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()

	// Pre-upgrade 1.x state: events 1 & 2 archived+deleted; event 3 retained.
	insertArchiveRefs(t, db, "legacy-run", "legacy-seg",
		archiveTestEvent{id: 1, hash: "leg-1", ts: 100, deleted: true},
		archiveTestEvent{id: 2, hash: "leg-2", ts: 200, deleted: true},
	)
	oldHash := sha256Hex("legacy-retained-key")
	insertTestUsageEvent(t, db, 3, "leg-3-retained", "req-3", 300, oldHash, "{}")
	seedUpgradedCopyInProvenance(t, db)

	// Simulate an already-stuck rc.2 error state before sealing/recovery.
	if err := repo.RecordFailure(ctx, errors.New("cannot verify archived identity evidence: no trusted identity checkpoint"), 350); err != nil {
		t.Fatal(err)
	}
	sealLegacyGapForTest(t, db)

	// Post-upgrade key binding and new v2 traffic.
	newHash := sha256Hex("v2-post-upgrade-key")
	insertTestAPIKeyIdentity(t, db, "key-v2")
	insertTestAPIKeyBinding(t, db, "key-v2", "rt-v2", newHash, 400, nil)
	insertTestUsageEvent(t, db, 4, "v2-ev-4", "req-4", 500, newHash, "{}")

	// Page 1 verifies ref 1 only; status=error must not flap during verification.
	first, err := repo.CatchUp(ctx, 1, 600)
	if err != nil || !first.Pending {
		t.Fatalf("first page = %+v, err = %v", first, err)
	}
	mid := stateSnapshot(t, repo)
	if mid.Status != "error" || mid.LastError == "" {
		t.Fatalf("verification page flapped error state: %+v", mid)
	}

	catchUpUntilSettled(t, repo, 601)

	final := stateSnapshot(t, repo)
	if final.Status != "ready" || final.LastError != "" || final.LastProcessedEventID != 4 || final.ProcessedEvents != 2 {
		t.Fatalf("final state = %+v, want ready last=4 processed=2", final)
	}
	if final.LegacyArchiveGap == nil || final.LegacyArchiveGap.Reason != sqliterepo.LegacyIdentityArchiveGapReason ||
		final.LegacyArchiveGap.DeletedRefCount != 2 || final.LegacyArchiveGap.MinEventID != 1 || final.LegacyArchiveGap.MaxEventID != 2 {
		t.Fatalf("LegacyArchiveGap = %+v", final.LegacyArchiveGap)
	}
	if rev, src := currentProjectionBindingRevision(t, db), currentSourceBindingRevision(t, db); rev != src {
		t.Fatalf("published revision = %d, source revision = %d", rev, src)
	}
	// Legacy deleted events have no fabricated projection rows.
	if p1, err := repo.GetProjectionByEventID(ctx, 1); err != nil || p1 != nil {
		t.Fatalf("legacy deleted event 1 unexpectedly projected: %+v err=%v", p1, err)
	}
	// Retained 1.x event projected as unknown (no binding covered it).
	p3, err := repo.GetProjectionByEventID(ctx, 3)
	if err != nil || p3 == nil || p3.APIKeyState != ports.StateUnknown || p3.APIKeyID != nil {
		t.Fatalf("retained 1.x event 3 = %+v err=%v", p3, err)
	}
	// Post-upgrade v2 event mapped to key-v2.
	p4, err := repo.GetProjectionByEventID(ctx, 4)
	if err != nil || p4 == nil || p4.APIKeyState != ports.StateMapped || p4.APIKeyID == nil || *p4.APIKeyID != "key-v2" {
		t.Fatalf("post-upgrade event 4 = %+v err=%v", p4, err)
	}
}

// When ALL 1.x raw usage_events were archived and deleted (usage_events is empty),
// bootstrap must advance last_processed_event_id to gap.MaxEventID with
// processed_events=0, survive a subsequent binding revision change while still
// empty, and then project new post-upgrade events cleanly.
func TestLegacyArchiveGapAllRawDeletedAndSubsequentBindingChange(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()

	insertArchiveRefs(t, db, "legacy-all-del", "seg-all-del",
		archiveTestEvent{id: 10, hash: "leg-all-10", ts: 100, deleted: true},
		archiveTestEvent{id: 20, hash: "leg-all-20", ts: 200, deleted: true},
	)
	seedUpgradedCopyInProvenance(t, db)
	sealLegacyGapForTest(t, db)

	catchUpUntilSettled(t, repo, 300)
	afterBootstrap := stateSnapshot(t, repo)
	if afterBootstrap.Status != "ready" || afterBootstrap.LastProcessedEventID != 20 || afterBootstrap.ProcessedEvents != 0 {
		t.Fatalf("all-deleted bootstrap state = %+v, want ready last=20 processed=0", afterBootstrap)
	}

	// Advance binding revision while usage_events is still completely empty.
	keyHash := sha256Hex("all-deleted-new-key")
	insertTestAPIKeyIdentity(t, db, "key-after-all-del")
	insertTestAPIKeyBinding(t, db, "key-after-all-del", "rt-1", keyHash, 400, nil)

	catchUpUntilSettled(t, repo, 450)
	afterBind := stateSnapshot(t, repo)
	if afterBind.Status != "ready" || afterBind.LastProcessedEventID != 20 || afterBind.ProcessedEvents != 0 {
		t.Fatalf("state after empty binding change = %+v, want ready last=20 processed=0", afterBind)
	}

	// New post-upgrade event arrives with id > gap.MaxEventID.
	insertTestUsageEvent(t, db, 21, "v2-ev-21", "req-21", 500, keyHash, "{}")
	catchUpUntilSettled(t, repo, 550)

	final := stateSnapshot(t, repo)
	if final.Status != "ready" || final.LastProcessedEventID != 21 || final.ProcessedEvents != 1 {
		t.Fatalf("final state = %+v, want ready last=21 processed=1", final)
	}
	p21, err := repo.GetProjectionByEventID(ctx, 21)
	if err != nil || p21 == nil || p21.APIKeyState != ports.StateMapped || p21.APIKeyID == nil || *p21.APIKeyID != "key-after-all-del" {
		t.Fatalf("event 21 projection = %+v err=%v", p21, err)
	}
}

// Cancel and restart midway through the initial multi-page bootstrap (even after
// page 1 already wrote retained projections) must resume idempotently without
// losing digest verification or fabricating rows.
func TestLegacyArchiveGapMultiPageRestartMidBootstrap(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()

	insertArchiveRefs(t, db, "legacy-restart", "seg-restart",
		archiveTestEvent{id: 1, hash: "leg-r-1", ts: 100, deleted: true},
		archiveTestEvent{id: 2, hash: "leg-r-2", ts: 200, deleted: true},
	)
	keyHash := sha256Hex("restart-key")
	insertTestAPIKeyIdentity(t, db, "key-restart")
	insertTestAPIKeyBinding(t, db, "key-restart", "rt-1", keyHash, 250, nil)
	insertTestUsageEvent(t, db, 3, "ret-r-3", "req-3", 300, keyHash, "{}")
	insertTestUsageEvent(t, db, 4, "ret-r-4", "req-4", 400, keyHash, "{}")

	seedUpgradedCopyInProvenance(t, db)
	sealLegacyGapForTest(t, db)

	// Drive 3 single-row pages: 2 verifyRefs pages + 1 replayRetained page (writes event 3).
	for i := range 3 {
		res, err := repo.CatchUp(ctx, 1, 500+int64(i))
		if err != nil || !res.Pending {
			t.Fatalf("page %d = %+v, err = %v", i, res, err)
		}
	}
	// Confirm event 3 was already persisted while checkpoint is still at rev=-1, last=0.
	if p3, err := repo.GetProjectionByEventID(ctx, 3); err != nil || p3 == nil {
		t.Fatalf("expected retained event 3 written before restart, got %+v err=%v", p3, err)
	}
	if rev := currentProjectionBindingRevision(t, db); rev != -1 {
		t.Fatalf("revision published prematurely before bootstrap completed: %d", rev)
	}

	// Simulate process restart with a fresh repository instance.
	restarted := New(db)
	catchUpUntilSettled(t, restarted, 600)

	final := stateSnapshot(t, restarted)
	if final.Status != "ready" || final.LastProcessedEventID != 4 || final.ProcessedEvents != 2 {
		t.Fatalf("final state after restart = %+v, want ready last=4 processed=2", final)
	}
	for _, id := range []int64{3, 4} {
		proj, err := restarted.GetProjectionByEventID(ctx, id)
		if err != nil || proj == nil || proj.APIKeyState != ports.StateMapped || proj.APIKeyID == nil || *proj.APIKeyID != "key-restart" {
			t.Fatalf("event %d after restart = %+v err=%v", id, proj, err)
		}
	}
}

// Mixed legacy-gap deleted refs and subsequent v2 archived deleted refs
// (including a non-contiguous retained event with id < gap.MaxEventID later
// archived in v2) must both verify across subsequent binding revision changes.
func TestLegacyArchiveGapCoexistsWithPostUpgradeV2Archives(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()

	// Non-contiguous 1.x history: event 10 deleted in 1.x, event 5 retained.
	insertArchiveRefs(t, db, "legacy-noncontig", "seg-legacy",
		archiveTestEvent{id: 10, hash: "leg-10", ts: 200, deleted: true},
	)
	retainedHash := sha256Hex("retained-5-key")
	insertTestUsageEvent(t, db, 5, "ret-5", "req-5", 150, retainedHash, "{}")
	seedUpgradedCopyInProvenance(t, db)
	sealLegacyGapForTest(t, db)

	// Initial bootstrap projects retained event 5 and advances checkpoint to 10.
	catchUpUntilSettled(t, repo, 300)
	p5 := mustGetProjection(t, repo, 5)

	// Post-upgrade key and event 11.
	v2Hash := sha256Hex("v2-key-a")
	insertTestAPIKeyIdentity(t, db, "key-v2-a")
	insertTestAPIKeyBinding(t, db, "key-v2-a", "rt-1", v2Hash, 400, nil)
	insertTestUsageEvent(t, db, 11, "v2-11", "req-11", 500, v2Hash, "{}")
	catchUpUntilSettled(t, repo, 550)
	p11 := mustGetProjection(t, repo, 11)

	// Archive and delete BOTH retained event 5 (id < gap.MaxEventID) and v2 event 11.
	insertArchiveRefs(t, db, "v2-run-1", "seg-v2-1",
		archiveTestEvent{id: 5, hash: "ret-5", ts: 150, keyHash: retainedHash, deleted: true},
		archiveTestEvent{id: 11, hash: "v2-11", ts: 500, keyHash: v2Hash, deleted: true},
	)

	// Another binding change + new event 12 triggers mixed legacy-gap + v2-archive recovery.
	v2HashB := sha256Hex("v2-key-b")
	insertTestAPIKeyIdentity(t, db, "key-v2-b")
	insertTestAPIKeyBinding(t, db, "key-v2-b", "rt-2", v2HashB, 600, nil)
	insertTestUsageEvent(t, db, 12, "v2-12", "req-12", 700, v2HashB, "{}")

	catchUpUntilSettled(t, repo, 750)
	final := stateSnapshot(t, repo)
	if final.Status != "ready" || final.LastProcessedEventID != 12 || final.ProcessedEvents != 3 {
		t.Fatalf("final mixed state = %+v, want ready last=12 processed=3", final)
	}
	requireProjectionIntact(t, repo, p5)
	requireProjectionIntact(t, repo, p11)
	p12, err := repo.GetProjectionByEventID(ctx, 12)
	if err != nil || p12 == nil || p12.APIKeyState != ports.StateMapped || p12.APIKeyID == nil || *p12.APIKeyID != "key-v2-b" {
		t.Fatalf("event 12 = %+v err=%v", p12, err)
	}
}

func mustGetProjection(t *testing.T, repo ports.Repository, id int64) *ports.UsageIdentityProjection {
	t.Helper()
	proj, err := repo.GetProjectionByEventID(context.Background(), id)
	if err != nil || proj == nil {
		t.Fatalf("projection %d = %+v err=%v", id, proj, err)
	}
	return proj
}

// Tampering with legacy archive gap provenance, digest, archive refs, v2 archived
// projections, or checkpoint invariants must always fail closed with ErrArchiveEvidence.
func TestLegacyArchiveGapRejectsTamperingAndReset(t *testing.T) {
	t.Run("provenance mismatch fails closed", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-tamper-prov", "seg-tp",
			archiveTestEvent{id: 1, hash: "tp-1", ts: 100, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		if _, err := db.Exec(`update upgrade_operations set source_fingerprint_after = 'forged'`); err != nil {
			t.Fatal(err)
		}
		_, err := repo.CatchUp(context.Background(), 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "legacy_archive_gap_provenance_mismatch") {
			t.Fatalf("provenance tamper error = %v", err)
		}
	})

	t.Run("deleted legacy ref removed breaks digest", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-tamper-del", "seg-td",
			archiveTestEvent{id: 1, hash: "td-1", ts: 100, deleted: true},
			archiveTestEvent{id: 2, hash: "td-2", ts: 200, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		if _, err := db.Exec(`delete from usage_archive_event_refs where event_hash = 'td-2'`); err != nil {
			t.Fatal(err)
		}
		_, err := repo.CatchUp(context.Background(), 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "legacy_archive_gap_mismatch") {
			t.Fatalf("missing legacy ref error = %v", err)
		}
	})

	t.Run("spurious projection inserted for legacy ref breaks digest", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-tamper-proj", "seg-tpr",
			archiveTestEvent{id: 1, hash: "tpr-1", ts: 100, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		if _, err := db.Exec(`insert into gateway_usage_identity_projection_v1 (
			usage_event_id, event_hash, request_id, evidence_timestamp_ms,
			api_key_state, api_key_source_hash, credential_state, credential_source_auth_id,
			schema_version, projected_at_ms
		) values (1, 'tpr-1', '', 100, 'unknown', '', 'unknown', '', 1, 200)`); err != nil {
			t.Fatal(err)
		}
		_, err := repo.CatchUp(context.Background(), 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "legacy_archive_gap_mismatch") {
			t.Fatalf("spurious legacy projection error = %v", err)
		}
	})

	t.Run("deleted v2 projection with id <= gap.MaxEventID cannot hide in legacy gap", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-hide", "seg-hide",
			archiveTestEvent{id: 10, hash: "hide-10", ts: 200, deleted: true},
		)
		hash := sha256Hex("hide-5-key")
		insertTestUsageEvent(t, db, 5, "hide-5", "req-5", 150, hash, "{}")
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		catchUpUntilSettled(t, repo, 300)

		insertArchiveRefs(t, db, "v2-hide", "seg-v2-hide",
			archiveTestEvent{id: 5, hash: "hide-5", ts: 150, keyHash: hash, deleted: true},
		)
		// Maliciously delete v2 projection for event 5 (whose id 5 <= gap.MaxEventID 10).
		if _, err := db.Exec(`delete from gateway_usage_identity_projection_v1 where usage_event_id = 5`); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-trigger")
		insertTestAPIKeyBinding(t, db, "key-trigger", "rt-1", sha256Hex("trigger"), 400, nil)

		_, err := repo.CatchUp(context.Background(), 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "legacy_archive_gap_mismatch") {
			t.Fatalf("missing v2 projection below gap.MaxEventID error = %v", err)
		}
	})

	t.Run("cleared archive refs while legacy gap exists fails closed", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-clear", "seg-clear",
			archiveTestEvent{id: 1, hash: "clr-1", ts: 100, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		if _, err := db.Exec(`delete from usage_archive_event_refs`); err != nil {
			t.Fatal(err)
		}
		_, err := repo.CatchUp(context.Background(), 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "legacy_archive_gap_mismatch") {
			t.Fatalf("cleared archive refs error = %v", err)
		}
	})

	t.Run("corrupted checkpoint rolled back behind gap.MaxEventID fails closed", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-back", "seg-back",
			archiveTestEvent{id: 10, hash: "bk-10", ts: 100, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		catchUpUntilSettled(t, repo, 300)

		if _, err := db.Exec(`update gateway_usage_identity_projection_state set last_processed_event_id = 5 where state_name = ?`, StateName); err != nil {
			t.Fatal(err)
		}
		insertTestAPIKeyIdentity(t, db, "key-back")
		insertTestAPIKeyBinding(t, db, "key-back", "rt-1", sha256Hex("bk"), 400, nil)

		_, err := repo.CatchUp(context.Background(), 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "no trusted identity checkpoint") {
			t.Fatalf("rolled-back checkpoint error = %v", err)
		}
	})

	t.Run("Reset remains refused when legacy archive gap exists", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-reset", "seg-reset",
			archiveTestEvent{id: 1, hash: "rst-1", ts: 100, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		catchUpUntilSettled(t, repo, 300)

		if err := repo.Reset(context.Background()); err == nil || !strings.Contains(err.Error(), "complete identity evidence") {
			t.Fatalf("Reset error = %v, want refusal", err)
		}
	})

	t.Run("widening sealed max_event_id without changing refs fails closed", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-widen", "seg-widen",
			archiveTestEvent{id: 1, hash: "wd-1", ts: 100, deleted: true},
			archiveTestEvent{id: 2, hash: "wd-2", ts: 200, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		if _, err := db.Exec(`update gateway_usage_identity_legacy_archive_gap set max_event_id = 500 where id = 1`); err != nil {
			t.Fatal(err)
		}
		_, err := repo.CatchUp(context.Background(), 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) || !strings.Contains(err.Error(), "legacy_archive_gap_mismatch") {
			t.Fatalf("widened max_event_id CatchUp error = %v", err)
		}
	})

	t.Run("mutating already-verified ref between pages fails closed before publishing ready", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()
		insertArchiveRefs(t, db, "leg-toctou", "seg-toctou",
			archiveTestEvent{id: 1, hash: "aa-ref-1", ts: 100, deleted: true},
			archiveTestEvent{id: 2, hash: "bb-ref-2", ts: 200, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)

		// Page 1 verifies aa-ref-1 only.
		res, err := repo.CatchUp(ctx, 1, 400)
		if err != nil || !res.Pending {
			t.Fatalf("page 1 = %+v err=%v", res, err)
		}
		// Mutate already-verified aa-ref-1 between page 1 and page 2.
		if _, err := db.Exec(`update usage_archive_event_refs set raw_deleted_at_ms = 1 where event_hash = 'aa-ref-1'`); err != nil {
			t.Fatal(err)
		}
		var finalErr error
		for i := range 10 {
			res, err = repo.CatchUp(ctx, 1, 401+int64(i))
			if err != nil {
				finalErr = err
				break
			}
			if !res.Pending {
				break
			}
		}
		if !errors.Is(finalErr, ports.ErrArchiveEvidence) || !strings.Contains(finalErr.Error(), "legacy_archive_gap_mismatch") {
			t.Fatalf("cross-page mutation error = %v, want legacy_archive_gap_mismatch", finalErr)
		}
		st := stateSnapshot(t, repo)
		if st.Status == "ready" {
			t.Fatalf("cross-page mutation must never publish ready: %+v", st)
		}
	})

	t.Run("mutating already-verified projected v2 ref ledger between pages fails closed before publishing ready", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		// Mixed history: legacy sealed ref (bb-leg-2) + projected v2 deleted ref (aa-v2-1, sorted BEFORE bb-leg-2).
		insertArchiveRefs(t, db, "leg-mixed-toctou", "seg-leg-mt",
			archiveTestEvent{id: 2, hash: "bb-leg-2", ts: 200, deleted: true},
		)
		v2Hash := sha256Hex("mixed-toctou-key")
		insertTestAPIKeyIdentity(t, db, "key-mt")
		insertTestAPIKeyBinding(t, db, "key-mt", "rt-1", v2Hash, 50, nil)
		insertTestUsageEvent(t, db, 1, "aa-v2-1", "req-1", 100, v2Hash, "{}")
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		catchUpUntilSettled(t, repo, 300)

		// Archive and delete v2 event 1.
		insertArchiveRefs(t, db, "v2-mixed-toctou", "seg-v2-mt",
			archiveTestEvent{id: 1, hash: "aa-v2-1", ts: 100, keyHash: v2Hash, deleted: true},
		)
		// Trigger mixed recovery under a new binding revision.
		insertTestAPIKeyIdentity(t, db, "key-mt-2")
		insertTestAPIKeyBinding(t, db, "key-mt-2", "rt-2", sha256Hex("mixed-toctou-key-2"), 400, nil)

		// Page 1 verifies aa-v2-1 (projected v2 ref).
		res, err := repo.CatchUp(ctx, 1, 500)
		if err != nil || !res.Pending {
			t.Fatalf("page 1 = %+v err=%v", res, err)
		}
		// Remove aa-v2-1's detached ledger row between page 1 and page 2.
		if _, err := db.Exec(`pragma foreign_keys = OFF`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`delete from usage_event_identity_ledger where event_hash = 'aa-v2-1'`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`pragma foreign_keys = ON`); err != nil {
			t.Fatal(err)
		}
		var finalErr error
		for i := range 10 {
			res, err = repo.CatchUp(ctx, 1, 501+int64(i))
			if err != nil {
				finalErr = err
				break
			}
			if !res.Pending {
				break
			}
		}
		if !errors.Is(finalErr, ports.ErrArchiveEvidence) {
			t.Fatalf("mixed cross-page v2 ledger deletion error = %v, want ErrArchiveEvidence", finalErr)
		}
		if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
			t.Fatalf("mixed cross-page mutation must never publish target revision %d", rev)
		}
	})

	t.Run("mutating archived v2 projection attribution after reverse-scan page commits fails closed", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		insertArchiveRefs(t, db, "leg-attr-toctou", "seg-leg-at",
			archiveTestEvent{id: 2, hash: "bb-leg-at-2", ts: 200, deleted: true},
		)
		v2Hash := sha256Hex("attr-toctou-key")
		insertTestAPIKeyIdentity(t, db, "key-at-1")
		insertTestAPIKeyBinding(t, db, "key-at-1", "rt-1", v2Hash, 50, nil)
		insertTestUsageEvent(t, db, 1, "aa-v2-at-1", "req-1", 100, v2Hash, "{}")
		insertTestUsageEvent(t, db, 3, "cc-ret-at-3", "req-3", 300, v2Hash, "{}")
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		catchUpUntilSettled(t, repo, 350)

		insertArchiveRefs(t, db, "v2-attr-toctou", "seg-v2-at",
			archiveTestEvent{id: 1, hash: "aa-v2-at-1", ts: 100, keyHash: v2Hash, deleted: true},
		)
		insertTestAPIKeyIdentity(t, db, "key-at-2")
		insertTestAPIKeyBinding(t, db, "key-at-2", "rt-2", sha256Hex("attr-toctou-key-2"), 400, nil)

		// Pages 1-2 complete verifyRefs (2 archive refs); page 3 verifies archived row 1 in verifyRows.
		for i := range 3 {
			res, err := repo.CatchUp(ctx, 1, 500+int64(i))
			if err != nil || !res.Pending {
				t.Fatalf("page %d = %+v err=%v", i+1, res, err)
			}
		}
		// Mutate archived row 1's attribution AFTER its verifyRows page committed,
		// keeping event_hash, evidence_timestamp_ms, schema_version, ledger, and binding revision unchanged.
		if _, err := db.Exec(`update gateway_usage_identity_projection_v1
			set api_key_state = 'mapped', api_key_id = 'key-at-2'
			where usage_event_id = 1`); err != nil {
			t.Fatal(err)
		}
		var finalErr error
		for i := range 10 {
			res, err := repo.CatchUp(ctx, 1, 510+int64(i))
			if err != nil {
				finalErr = err
				break
			}
			if !res.Pending {
				break
			}
		}
		if !errors.Is(finalErr, ports.ErrArchiveEvidence) {
			t.Fatalf("post-verifyRows attribution mutation error = %v, want ErrArchiveEvidence", finalErr)
		}
		if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
			t.Fatalf("post-verifyRows attribution mutation must never publish target revision %d", rev)
		}
	})

	t.Run("mutating archived v2 projection projected_at_ms to 0 after reverse-scan page commits fails closed", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		insertArchiveRefs(t, db, "leg-projat-toctou", "seg-leg-pa",
			archiveTestEvent{id: 2, hash: "bb-leg-pa-2", ts: 200, deleted: true},
		)
		v2Hash := sha256Hex("projat-toctou-key")
		insertTestAPIKeyIdentity(t, db, "key-pa-1")
		insertTestAPIKeyBinding(t, db, "key-pa-1", "rt-1", v2Hash, 50, nil)
		insertTestUsageEvent(t, db, 1, "aa-v2-pa-1", "req-1", 100, v2Hash, "{}")
		insertTestUsageEvent(t, db, 3, "cc-ret-pa-3", "req-3", 300, v2Hash, "{}")
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		catchUpUntilSettled(t, repo, 350)

		insertArchiveRefs(t, db, "v2-projat-toctou", "seg-v2-pa",
			archiveTestEvent{id: 1, hash: "aa-v2-pa-1", ts: 100, keyHash: v2Hash, deleted: true},
		)
		insertTestAPIKeyIdentity(t, db, "key-pa-2")
		insertTestAPIKeyBinding(t, db, "key-pa-2", "rt-2", sha256Hex("projat-toctou-key-2"), 400, nil)

		for i := range 3 {
			res, err := repo.CatchUp(ctx, 1, 500+int64(i))
			if err != nil || !res.Pending {
				t.Fatalf("page %d = %+v err=%v", i+1, res, err)
			}
		}
		if _, err := db.Exec(`update gateway_usage_identity_projection_v1 set projected_at_ms = 0 where usage_event_id = 1`); err != nil {
			t.Fatal(err)
		}
		var finalErr error
		for i := range 10 {
			res, err := repo.CatchUp(ctx, 1, 510+int64(i))
			if err != nil {
				finalErr = err
				break
			}
			if !res.Pending {
				break
			}
		}
		if !errors.Is(finalErr, ports.ErrArchiveEvidence) {
			t.Fatalf("post-verifyRows projected_at_ms=0 error = %v, want ErrArchiveEvidence", finalErr)
		}
		if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
			t.Fatalf("post-verifyRows projected_at_ms=0 must never publish target revision %d", rev)
		}
	})

	t.Run("sealed marker with both seal row and archive refs removed rejects CatchUp and Reset", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		insertArchiveRefs(t, db, "leg-lost-all", "seg-lost-all",
			archiveTestEvent{id: 1, hash: "leg-lost-1", ts: 100, deleted: true},
		)
		keyHash := sha256Hex("lost-all-key")
		insertTestAPIKeyIdentity(t, db, "key-lost-1")
		insertTestAPIKeyBinding(t, db, "key-lost-1", "rt-1", keyHash, 150, nil)
		insertTestUsageEvent(t, db, 2, "ret-lost-2", "req-2", 200, keyHash, "{}")
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		catchUpUntilSettled(t, repo, 300)

		// Partial restore loses BOTH singleton seal row AND all deleted archive refs,
		// while upgrade_operations still records legacy_archive_gap_state = 'sealed'.
		if _, err := db.Exec(`delete from gateway_usage_identity_legacy_archive_gap where id = 1`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`delete from usage_archive_event_refs`); err != nil {
			t.Fatal(err)
		}
		if err := repo.Reset(ctx); err == nil {
			t.Fatal("Reset must fail closed when upgrade_operations marks legacy_archive_gap_state = 'sealed'")
		}
		// Binding revision bump must NOT silently downgrade to fullRebuild and publish ready.
		insertTestAPIKeyIdentity(t, db, "key-lost-2")
		insertTestAPIKeyBinding(t, db, "key-lost-2", "rt-2", sha256Hex("lost-all-key-2"), 400, nil)
		_, err := repo.CatchUp(ctx, 10, 500)
		if !errors.Is(err, ports.ErrArchiveEvidence) {
			t.Fatalf("CatchUp with sealed marker + missing seal & refs error = %v, want ErrArchiveEvidence", err)
		}
		if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
			t.Fatalf("damaged sealed store must never publish target revision %d", rev)
		}
	})

	t.Run("pure-v2 preserved recovery fails closed when last deleted ref disappears between pages", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		keyHash := sha256Hex("pure-v2-disappear")
		insertTestAPIKeyIdentity(t, db, "key-dis-1")
		insertTestAPIKeyBinding(t, db, "key-dis-1", "rt-1", keyHash, 50, nil)
		insertTestUsageEvent(t, db, 1, "v2-dis-1", "req-1", 100, keyHash, "{}")
		insertTestUsageEvent(t, db, 2, "v2-dis-2", "req-2", 200, keyHash, "{}")
		catchUpUntilSettled(t, repo, 250)

		insertArchiveRefs(t, db, "v2-dis-run", "seg-dis",
			archiveTestEvent{id: 1, hash: "v2-dis-1", ts: 100, keyHash: keyHash, deleted: true},
		)
		insertTestAPIKeyIdentity(t, db, "key-dis-2")
		insertTestAPIKeyBinding(t, db, "key-dis-2", "rt-2", sha256Hex("pure-v2-disappear-2"), 300, nil)

		// Page 1 verifies archive ref 1 and commits; recovery is now in progress.
		res, err := repo.CatchUp(ctx, 1, 350)
		if err != nil || !res.Pending {
			t.Fatalf("page 1 = %+v err=%v", res, err)
		}
		// Remove the last deleted archive ref between pages.
		if _, err := db.Exec(`delete from usage_archive_event_refs`); err != nil {
			t.Fatal(err)
		}
		// Must fail closed on this call AND on subsequent retries, never downgrading to fullRebuild.
		for attempt := range 2 {
			_, err := repo.CatchUp(ctx, 1, 360+int64(attempt))
			if !errors.Is(err, ports.ErrArchiveEvidence) {
				t.Fatalf("attempt %d after removing last deleted ref error = %v, want ErrArchiveEvidence", attempt+1, err)
			}
			if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
				t.Fatalf("attempt %d published target revision %d despite missing archive evidence", attempt+1, rev)
			}
		}
		if err := repo.Reset(ctx); err == nil {
			t.Fatal("Reset must fail closed while orphaned archived projections exist")
		}
	})

	t.Run("pure-v2 preserved recovery fails closed across retry restart and Reset when both last ref and archived projection disappear", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		keyHash := sha256Hex("pure-v2-disappear-both")
		insertTestAPIKeyIdentity(t, db, "key-disb-1")
		insertTestAPIKeyBinding(t, db, "key-disb-1", "rt-1", keyHash, 50, nil)
		insertTestUsageEvent(t, db, 1, "v2-disb-1", "req-1", 100, keyHash, "{}")
		insertTestUsageEvent(t, db, 2, "v2-disb-2", "req-2", 200, keyHash, "{}")
		catchUpUntilSettled(t, repo, 250)

		insertArchiveRefs(t, db, "v2-disb-run", "seg-disb",
			archiveTestEvent{id: 1, hash: "v2-disb-1", ts: 100, keyHash: keyHash, deleted: true},
		)
		insertTestAPIKeyIdentity(t, db, "key-disb-2")
		insertTestAPIKeyBinding(t, db, "key-disb-2", "rt-2", sha256Hex("pure-v2-disappear-both-2"), 300, nil)

		// Page 1 verifies archive ref 1 and commits; preserved recovery is now in flight.
		res, err := repo.CatchUp(ctx, 1, 350)
		if err != nil || !res.Pending {
			t.Fatalf("page 1 = %+v err=%v", res, err)
		}
		// Remove BOTH the last deleted archive ref AND its archived canonical projection,
		// leaving the detached usage_event_identity_ledger row intact.
		if _, err := db.Exec(`delete from usage_archive_event_refs`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`delete from gateway_usage_identity_projection_v1 where usage_event_id = 1`); err != nil {
			t.Fatal(err)
		}
		// Immediate call AND subsequent retry must both fail closed without publishing ready.
		for attempt := range 2 {
			_, err := repo.CatchUp(ctx, 1, 360+int64(attempt))
			if !errors.Is(err, ports.ErrArchiveEvidence) {
				t.Fatalf("attempt %d after removing ref & projection error = %v, want ErrArchiveEvidence", attempt+1, err)
			}
			if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
				t.Fatalf("attempt %d published target revision %d despite detached ledger evidence", attempt+1, rev)
			}
		}
		// Fresh repository instance (process restart losing in-memory recovery cursor) must STILL fail closed.
		restartedRepo := New(db)
		if _, err := restartedRepo.CatchUp(ctx, 10, 370); !errors.Is(err, ports.ErrArchiveEvidence) {
			t.Fatalf("restarted repo CatchUp error = %v, want ErrArchiveEvidence", err)
		}
		if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
			t.Fatalf("restarted repo published target revision %d despite detached ledger evidence", rev)
		}
		if err := restartedRepo.Reset(ctx); err == nil {
			t.Fatal("Reset must fail closed while detached identity ledger evidence exists")
		}
	})

	t.Run("deleting a replayed retained projection between pages fails closed before publishing ready", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		insertArchiveRefs(t, db, "leg-ret-del", "seg-ret-del",
			archiveTestEvent{id: 1, hash: "leg-rd-1", ts: 100, deleted: true},
		)
		keyHash := sha256Hex("ret-del-key")
		insertTestAPIKeyIdentity(t, db, "key-rd-1")
		insertTestAPIKeyBinding(t, db, "key-rd-1", "rt-1", keyHash, 150, nil)
		insertTestUsageEvent(t, db, 2, "ret-rd-2", "req-2", 200, keyHash, "{}")
		insertTestUsageEvent(t, db, 3, "ret-rd-3", "req-3", 300, keyHash, "{}")
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)

		// Page 1: verifyRefs (1 legacy ref); Page 2: verifyRows (0 rows) + replayRetained page 1 (event 2).
		for i := range 2 {
			res, err := repo.CatchUp(ctx, 1, 400+int64(i))
			if err != nil || !res.Pending {
				t.Fatalf("page %d = %+v err=%v", i+1, res, err)
			}
		}
		if proj, err := repo.GetProjectionByEventID(ctx, 2); err != nil || proj == nil {
			t.Fatalf("expected event 2 projection after page 2, got proj=%+v err=%v", proj, err)
		}
		// Delete the just-replayed retained projection for event 2 before page 3 finishes.
		if _, err := db.Exec(`delete from gateway_usage_identity_projection_v1 where usage_event_id = 2`); err != nil {
			t.Fatal(err)
		}
		var finalErr error
		for i := range 10 {
			res, err := repo.CatchUp(ctx, 1, 410+int64(i))
			if err != nil {
				finalErr = err
				break
			}
			if !res.Pending {
				break
			}
		}
		if !errors.Is(finalErr, ports.ErrArchiveEvidence) {
			t.Fatalf("deleted retained projection error = %v, want ErrArchiveEvidence", finalErr)
		}
		if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
			t.Fatalf("deleted retained projection must never publish target revision %d", rev)
		}
	})

	t.Run("mutating a replayed retained projection attribution between pages fails closed before publishing ready", func(t *testing.T) {
		db, repo := setupTestDB(t)
		ctx := context.Background()

		insertArchiveRefs(t, db, "leg-ret-mut", "seg-ret-mut",
			archiveTestEvent{id: 1, hash: "leg-rm-1", ts: 100, deleted: true},
		)
		keyHash := sha256Hex("ret-mut-key")
		insertTestAPIKeyIdentity(t, db, "key-rm-1")
		insertTestAPIKeyIdentity(t, db, "key-rm-2")
		insertTestAPIKeyBinding(t, db, "key-rm-1", "rt-1", keyHash, 150, nil)
		insertTestUsageEvent(t, db, 2, "ret-rm-2", "req-2", 200, keyHash, "{}")
		insertTestUsageEvent(t, db, 3, "ret-rm-3", "req-3", 300, keyHash, "{}")
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)

		// Page 1: verifyRefs (1 legacy ref); Page 2: verifyRows (0 rows) + replayRetained page 1 (event 2).
		for i := range 2 {
			res, err := repo.CatchUp(ctx, 1, 400+int64(i))
			if err != nil || !res.Pending {
				t.Fatalf("page %d = %+v err=%v", i+1, res, err)
			}
		}
		if proj, err := repo.GetProjectionByEventID(ctx, 2); err != nil || proj == nil {
			t.Fatalf("expected event 2 projection after page 2, got proj=%+v err=%v", proj, err)
		}
		// Mutate event 2's canonical attribution without changing event_hash, timestamp, request_id, or binding revision.
		if _, err := db.Exec(`update gateway_usage_identity_projection_v1
			set api_key_state = 'mapped', api_key_id = 'key-rm-2'
			where usage_event_id = 2`); err != nil {
			t.Fatal(err)
		}
		var finalErr error
		for i := range 10 {
			res, err := repo.CatchUp(ctx, 1, 410+int64(i))
			if err != nil {
				finalErr = err
				break
			}
			if !res.Pending {
				break
			}
		}
		if !errors.Is(finalErr, ports.ErrArchiveEvidence) {
			t.Fatalf("mutated retained projection attribution error = %v, want ErrArchiveEvidence", finalErr)
		}
		if rev := currentProjectionBindingRevision(t, db); rev == currentSourceBindingRevision(t, db) {
			t.Fatalf("mutated retained projection attribution must never publish target revision %d", rev)
		}
	})

	t.Run("GetState omits unverified legacy gap while keeping diagnostic state readable", func(t *testing.T) {
		db, repo := setupTestDB(t)
		insertArchiveRefs(t, db, "leg-getstate", "seg-gs",
			archiveTestEvent{id: 1, hash: "gs-1", ts: 100, deleted: true},
		)
		seedUpgradedCopyInProvenance(t, db)
		sealLegacyGapForTest(t, db)
		if _, err := db.Exec(`update upgrade_operations set backup_manifest_sha256 = 'forged'`); err != nil {
			t.Fatal(err)
		}
		st, err := repo.GetState(context.Background())
		if err != nil {
			t.Fatalf("GetState on tampered provenance should stay readable: %v", err)
		}
		if st.LegacyArchiveGap != nil {
			t.Fatalf("GetState must omit unverified legacy gap, got %+v", st.LegacyArchiveGap)
		}
	})
}

// A binding revision bump midway through multi-page legacy verification must
// discard the stale in-memory digest cursor and cleanly converge to the new revision.
func TestLegacyArchiveGapBindingBumpMidVerificationRestartsCleanly(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()

	insertArchiveRefs(t, db, "leg-bump", "seg-bump",
		archiveTestEvent{id: 1, hash: "aa-bump-1", ts: 100, deleted: true},
		archiveTestEvent{id: 2, hash: "bb-bump-2", ts: 200, deleted: true},
	)
	keyHash := sha256Hex("bump-key")
	insertTestUsageEvent(t, db, 3, "ret-bump-3", "req-3", 300, keyHash, "{}")
	seedUpgradedCopyInProvenance(t, db)
	sealLegacyGapForTest(t, db)

	// Page 1 starts verification under revision 0.
	res, err := repo.CatchUp(ctx, 1, 400)
	if err != nil || !res.Pending {
		t.Fatalf("page 1 = %+v err=%v", res, err)
	}
	// Bump source_binding_revision between pages.
	insertTestAPIKeyIdentity(t, db, "key-bump")
	insertTestAPIKeyBinding(t, db, "key-bump", "rt-1", keyHash, 250, nil)

	catchUpUntilSettled(t, repo, 450)
	st := stateSnapshot(t, repo)
	if st.Status != "ready" || st.LastProcessedEventID != 3 || st.ProcessedEvents != 1 {
		t.Fatalf("state after mid-verification revision bump = %+v", st)
	}
	p3, err := repo.GetProjectionByEventID(ctx, 3)
	if err != nil || p3 == nil || p3.APIKeyState != ports.StateMapped || p3.APIKeyID == nil || *p3.APIKeyID != "key-bump" {
		t.Fatalf("event 3 = %+v err=%v", p3, err)
	}
}
