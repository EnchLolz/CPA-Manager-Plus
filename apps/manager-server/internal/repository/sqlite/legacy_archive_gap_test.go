package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func seedUpgradedLegacyArchiveDB(t *testing.T, stateStatus string) *sql.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "upgraded-legacy.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	stmts := []string{
		`insert into upgrade_operations (
			id, stage, last_forward_stage, revision, domains_done, source_kind, source_version,
			source_root, source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
			reconciliation, verification, manual_items, error_code, error_detail, created_at_ms, updated_at_ms
		) values (
			1, 'copy_in', 'copy_in', 1, '["source_copy"]', 'upgraded-legacy', 'v1.14.10',
			'/legacy', 'fp-before', 'fp-after', 'backup-manifest-sha',
			'{}', '{}', '[]', '', '', 1000, 1000
		)`,
		`insert into usage_archive_runs (
			id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
			event_count, created_at_ms, updated_at_ms
		) values ('legacy-run-1', 'retention', 1, 'gzip-jsonl-v1', 'completed', 5000, 2, 2, 100, 200)`,
		`insert into usage_archive_segments (
			run_id, sequence, status, file_name, first_event_id, last_event_id,
			min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
			content_sha256, event_hash_digest, created_at_ms
		) values ('legacy-run-1', 1, 'verified', 'seg-001.jsonl.gz', 1, 2, 1000, 2000, 2, 10, 5, 'sha', 'digest', 100)`,
		`insert into usage_event_identity_ledger (event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms)
			values ('legacy-ev-1', null, 1000, 0, 100, 200), ('legacy-ev-2', null, 2000, 0, 100, 200)`,
		`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
			values ('legacy-ev-1', 'legacy-run-1', 1, 1, 1000, 150, 300), ('legacy-ev-2', 'legacy-run-1', 1, 2, 2000, 150, 400)`,
		`insert into usage_archive_deleted_coverage_daily (utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms)
			values (0, 2, 1000, 2000)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed statement failed (%s): %v", stmt, err)
		}
	}
	if stateStatus != "" && stateStatus != "pending" {
		if _, err := db.Exec(`update gateway_usage_identity_projection_state
			set status = ?, last_error = 'cannot verify archived identity evidence: no trusted identity checkpoint'
			where state_name = 'canonical_identity_v1'`, stateStatus); err != nil {
			t.Fatalf("set projection state status: %v", err)
		}
	}
	return db
}

func TestSealLegacyIdentityArchiveGapEligibilityAndIdempotency(t *testing.T) {
	ctx := context.Background()
	db := seedUpgradedLegacyArchiveDB(t, "pending")

	sealed, err := SealLegacyIdentityArchiveGapIfEligible(ctx, db, 9999)
	if err != nil {
		t.Fatalf("SealLegacyIdentityArchiveGapIfEligible: %v", err)
	}
	if !sealed {
		t.Fatal("expected legacy archive gap to be sealed")
	}

	// Second seal call must be an idempotent no-op and preserve original sealed_at_ms.
	sealedAgain, err := SealLegacyIdentityArchiveGapIfEligible(ctx, db, 12345)
	if err != nil {
		t.Fatalf("second SealLegacyIdentityArchiveGapIfEligible: %v", err)
	}
	if sealedAgain {
		t.Fatal("expected second seal call to be a no-op")
	}

	gap, err := LoadVerifiedLegacyIdentityArchiveGap(ctx, db)
	if err != nil || gap == nil {
		t.Fatalf("LoadVerifiedLegacyIdentityArchiveGap = %+v, err = %v", gap, err)
	}
	if gap.Reason != LegacyIdentityArchiveGapReason ||
		gap.DeletedRefCount != 2 ||
		gap.MinEventID != 1 || gap.MaxEventID != 2 ||
		gap.MinTimestampMS != 1000 || gap.MaxTimestampMS != 2000 ||
		gap.MaxRawDeletedAtMS != 400 ||
		gap.SealedAtMS != 9999 {
		t.Fatalf("unexpected sealed gap = %+v", gap)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := VerifyLegacyIdentityArchiveGapTx(ctx, tx); err != nil {
		t.Fatalf("VerifyLegacyIdentityArchiveGapTx: %v", err)
	}
}

func TestMigrateAutoSealsAlreadyUpgradedStuckStore(t *testing.T) {
	ctx := context.Background()
	db := seedUpgradedLegacyArchiveDB(t, "error")

	// Simulate an already-upgraded v2.0.0-rc.2 store re-opened by the fixed binary.
	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate on already-upgraded stuck store: %v", err)
	}
	gap, err := LoadVerifiedLegacyIdentityArchiveGap(ctx, db)
	if err != nil || gap == nil {
		t.Fatalf("LoadVerifiedLegacyIdentityArchiveGap after Migrate = %+v, err = %v", gap, err)
	}
	if gap.DeletedRefCount != 2 || gap.MaxEventID != 2 {
		t.Fatalf("unexpected auto-sealed gap = %+v", gap)
	}
}

func TestSealLegacyIdentityArchiveGapRefusesIneligibleStores(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, db *sql.DB)
	}{
		{
			name: "missing upgrade_operations row",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`delete from upgrade_operations`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "wrong source_kind",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`update upgrade_operations set source_kind = 'fresh'`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing source_copy domain",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`update upgrade_operations set domains_done = '["cpa_config"]'`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing backup manifest digest",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`update upgrade_operations set backup_manifest_sha256 = ''`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "initialized checkpoint",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`update gateway_usage_identity_projection_state set binding_revision = 0, last_processed_event_id = 2, processed_events = 2`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "non-empty projection table",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`insert into gateway_usage_identity_projection_v1 (
					usage_event_id, event_hash, request_id, evidence_timestamp_ms,
					api_key_state, api_key_source_hash, credential_state, credential_source_auth_id,
					schema_version, projected_at_ms
				) values (10, 'ev-10', '', 5000, 'unknown', '', 'unknown', '', 1, 5001)`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "attached ledger row",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`update usage_event_identity_ledger set raw_event_id = 1 where event_hash = 'legacy-ev-1'`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "lingering raw usage_events row",
			mutate: func(t *testing.T, db *sql.DB) {
				if _, err := db.Exec(`insert into usage_events (id, event_hash, timestamp_ms, timestamp, model, created_at_ms)
					values (1, 'legacy-ev-1', 1000, '1970-01-01T00:00:01Z', 'gpt-4', 1000)`); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := seedUpgradedLegacyArchiveDB(t, "pending")
			tc.mutate(t, db)
			sealed, err := SealLegacyIdentityArchiveGapIfEligible(ctx, db, 9999)
			if err != nil {
				t.Fatalf("SealLegacyIdentityArchiveGapIfEligible error = %v", err)
			}
			if sealed {
				t.Fatalf("expected sealing to be refused for %s", tc.name)
			}
			exists, err := LegacyIdentityArchiveGapExists(db)
			if err != nil || exists {
				t.Fatalf("LegacyIdentityArchiveGapExists = %t, err = %v; want false", exists, err)
			}
		})
	}
}

func TestVerifyLegacyIdentityArchiveGapDetectsTampering(t *testing.T) {
	t.Run("provenance mismatch", func(t *testing.T) {
		ctx := context.Background()
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if sealed, err := SealLegacyIdentityArchiveGapIfEligible(ctx, db, 9999); err != nil || !sealed {
			t.Fatalf("seal = %t, err = %v", sealed, err)
		}
		if _, err := db.Exec(`update upgrade_operations set backup_manifest_sha256 = 'tampered-manifest'`); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadVerifiedLegacyIdentityArchiveGap(ctx, db); !errors.Is(err, ErrLegacyArchiveGapProvenance) {
			t.Fatalf("LoadVerifiedLegacyIdentityArchiveGap error = %v, want ErrLegacyArchiveGapProvenance", err)
		}
	})

	t.Run("deleted ref mutation breaks refs_digest", func(t *testing.T) {
		ctx := context.Background()
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if sealed, err := SealLegacyIdentityArchiveGapIfEligible(ctx, db, 9999); err != nil || !sealed {
			t.Fatalf("seal = %t, err = %v", sealed, err)
		}
		if _, err := db.Exec(`update usage_archive_event_refs set raw_deleted_at_ms = 401 where event_hash = 'legacy-ev-2'`); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := VerifyLegacyIdentityArchiveGapTx(ctx, tx); !errors.Is(err, ErrLegacyArchiveGapMismatch) {
			t.Fatalf("VerifyLegacyIdentityArchiveGapTx error = %v, want ErrLegacyArchiveGapMismatch", err)
		}
	})

	t.Run("widening sealed bounds without changing refs fails closed", func(t *testing.T) {
		ctx := context.Background()
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if sealed, err := SealLegacyIdentityArchiveGapIfEligible(ctx, db, 9999); err != nil || !sealed {
			t.Fatalf("seal = %t, err = %v", sealed, err)
		}
		if _, err := db.Exec(`update gateway_usage_identity_legacy_archive_gap set max_event_id = 999 where id = 1`); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := VerifyLegacyIdentityArchiveGapTx(ctx, tx); !errors.Is(err, ErrLegacyArchiveGapMismatch) {
			t.Fatalf("widened max_event_id error = %v, want ErrLegacyArchiveGapMismatch", err)
		}
	})
}

func TestMigratePreventsRetroactiveSealingAndHandlesNullAndOlderUpgradeSchema(t *testing.T) {
	t.Run("damaged store missing canonical projection tables is never auto-sealed across repeated Migrate calls", func(t *testing.T) {
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if _, err := db.Exec(`drop table gateway_usage_identity_projection_v1`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`drop table gateway_usage_identity_projection_state`); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("first Migrate on damaged store: %v", err)
		}
		// Simulate CatchUp failing and recording status='error', followed by a restart (second Migrate).
		if _, err := db.Exec(`update gateway_usage_identity_projection_state set status = 'error', last_error = 'no trusted identity checkpoint' where state_name = 'canonical_identity_v1'`); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("second Migrate on damaged store: %v", err)
		}
		var gapState string
		if err := db.QueryRow(`select legacy_archive_gap_state from upgrade_operations where id = 1`).Scan(&gapState); err != nil {
			t.Fatalf("read legacy_archive_gap_state: %v", err)
		}
		if gapState != LegacyArchiveGapStateNone {
			t.Fatalf("legacy_archive_gap_state = %q, want %q", gapState, LegacyArchiveGapStateNone)
		}
		exists, err := LegacyIdentityArchiveGapExists(db)
		if err != nil || exists {
			t.Fatalf("LegacyIdentityArchiveGapExists after repeated Migrate = %t err=%v, want false", exists, err)
		}
	})

	t.Run("damaged store preserving table schemas but losing checkpoint row is never auto-sealed", func(t *testing.T) {
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if _, err := db.Exec(`delete from gateway_usage_identity_projection_state`); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("first Migrate after checkpoint row loss: %v", err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("second Migrate after checkpoint row loss: %v", err)
		}
		var gapState string
		if err := db.QueryRow(`select legacy_archive_gap_state from upgrade_operations where id = 1`).Scan(&gapState); err != nil {
			t.Fatalf("read legacy_archive_gap_state: %v", err)
		}
		if gapState != LegacyArchiveGapStateNone {
			t.Fatalf("legacy_archive_gap_state = %q, want %q", gapState, LegacyArchiveGapStateNone)
		}
		exists, err := LegacyIdentityArchiveGapExists(db)
		if err != nil || exists {
			t.Fatalf("LegacyIdentityArchiveGapExists after checkpoint row loss = %t err=%v, want false", exists, err)
		}
	})

	t.Run("corrupt ready checkpoint with binding_revision=-1 and finished_at_ms is never normalized into a legacy seal", func(t *testing.T) {
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if _, err := db.Exec(`update gateway_usage_identity_projection_state
			set status = 'ready', binding_revision = -1, last_processed_event_id = 0, processed_events = 0, finished_at_ms = 123456
			where state_name = 'canonical_identity_v1' and schema_version = 1`); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("first Migrate on corrupt ready checkpoint: %v", err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("second Migrate on corrupt ready checkpoint: %v", err)
		}
		var gapState string
		if err := db.QueryRow(`select legacy_archive_gap_state from upgrade_operations where id = 1`).Scan(&gapState); err != nil {
			t.Fatalf("read legacy_archive_gap_state: %v", err)
		}
		if gapState != LegacyArchiveGapStateNone {
			t.Fatalf("legacy_archive_gap_state = %q, want %q", gapState, LegacyArchiveGapStateNone)
		}
		exists, err := LegacyIdentityArchiveGapExists(db)
		if err != nil || exists {
			t.Fatalf("LegacyIdentityArchiveGapExists after corrupt ready checkpoint = %t err=%v, want false", exists, err)
		}
	})

	t.Run("pre-binding_revision checkpoint schema is never normalized into a legacy seal", func(t *testing.T) {
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		// Drop triggers referencing gateway_usage_identity_projection_state and
		// recreate the state table without binding_revision to simulate a pre-revision schema.
		for _, stmt := range []string{
			`drop trigger if exists gateway_source_binding_revision_invalidate_projection`,
			`drop table gateway_usage_identity_projection_state`,
			`create table gateway_usage_identity_projection_state (
				state_name text primary key,
				schema_version integer not null,
				status text not null default 'pending',
				last_processed_event_id integer not null default 0,
				target_event_id integer not null default 0,
				processed_events integer not null default 0,
				last_run_started_at_ms integer,
				finished_at_ms integer,
				last_error text,
				updated_at_ms integer not null default 0
			)`,
			`insert into gateway_usage_identity_projection_state (
				state_name, schema_version, status, last_processed_event_id, target_event_id, processed_events, updated_at_ms
			) values ('canonical_identity_v1', 1, 'pending', 0, 0, 0, 0)`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("setup pre-binding_revision schema (%s): %v", stmt, err)
			}
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("first Migrate on pre-binding_revision schema: %v", err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("second Migrate on pre-binding_revision schema: %v", err)
		}
		var gapState string
		if err := db.QueryRow(`select legacy_archive_gap_state from upgrade_operations where id = 1`).Scan(&gapState); err != nil {
			t.Fatalf("read legacy_archive_gap_state: %v", err)
		}
		if gapState != LegacyArchiveGapStateNone {
			t.Fatalf("legacy_archive_gap_state = %q, want %q", gapState, LegacyArchiveGapStateNone)
		}
		exists, err := LegacyIdentityArchiveGapExists(db)
		if err != nil || exists {
			t.Fatalf("LegacyIdentityArchiveGapExists on pre-binding_revision schema = %t err=%v, want false", exists, err)
		}
	})

	t.Run("store finalized as none cannot later seal post-upgrade v2 deletions", func(t *testing.T) {
		ctx := context.Background()
		db, err := Open(filepath.Join(t.TempDir(), "zero-archive-upgraded.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if _, err := db.Exec(`insert into upgrade_operations (
			id, stage, last_forward_stage, revision, domains_done, source_kind, source_version,
			source_root, source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
			reconciliation, verification, manual_items, error_code, error_detail, created_at_ms, updated_at_ms
		) values (
			1, 'copy_in', 'copy_in', 1, '["source_copy"]', 'upgraded-legacy', 'v1.14.10',
			'/legacy', 'fp-before', 'fp-after', 'backup-sha', '{}', '{}', '[]', '', '', 1000, 1000
		)`); err != nil {
			t.Fatal(err)
		}
		// Copy-in sealing on a 0-archive DB closes legacy_archive_gap_state='none'.
		if sealed, err := SealLegacyIdentityArchiveGapAtCopyIn(ctx, db, 1100); err != nil || sealed {
			t.Fatalf("SealLegacyIdentityArchiveGapAtCopyIn = %t err=%v, want false, nil", sealed, err)
		}
		// Simulate later post-upgrade v2 deletions plus wiped projection state.
		for _, stmt := range []string{
			`insert into usage_archive_runs (
				id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
				event_count, created_at_ms, updated_at_ms
			) values ('v2-run', 'retention', 1, 'gzip-jsonl-v1', 'completed', 5000, 1, 1, 2000, 2100)`,
			`insert into usage_archive_segments (
				run_id, sequence, status, file_name, first_event_id, last_event_id,
				min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
				content_sha256, event_hash_digest, created_at_ms
			) values ('v2-run', 1, 'verified', 'seg-1.jsonl.gz', 1, 1, 2000, 2000, 1, 10, 5, 'sha', 'dig', 2000)`,
			`insert into usage_event_identity_ledger (event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms)
				values ('v2-ev-1', null, 2000, 0, 2000, 2100)`,
			`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
				values ('v2-ev-1', 'v2-run', 1, 1, 2000, 2050, 2100)`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("seed v2 archive (%s): %v", stmt, err)
			}
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("Migrate after v2 deletions: %v", err)
		}
		exists, err := LegacyIdentityArchiveGapExists(db)
		if err != nil || exists {
			t.Fatalf("v2 deletions must never be sealed as legacy gap: exists=%t err=%v", exists, err)
		}
	})

	t.Run("deferred copy-in store with upgrade_historical_backfill never seals", func(t *testing.T) {
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if _, err := db.Exec(`insert into upgrade_historical_backfill (
			id, status, source_path, source_db_sha256, source_fingerprint, updated_at_ms
		) values (1, 'completed', '/legacy/manager.db', 'src-sha', 'src-fp', 1000)`); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("Migrate on deferred store: %v", err)
		}
		exists, err := LegacyIdentityArchiveGapExists(db)
		if err != nil || exists {
			t.Fatalf("deferred store must never seal legacy gap: exists=%t err=%v", exists, err)
		}
	})

	t.Run("projection state with finished_at_ms set is never auto-sealed", func(t *testing.T) {
		ctx := context.Background()
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if _, err := db.Exec(`update gateway_usage_identity_projection_state set finished_at_ms = 500 where state_name = 'canonical_identity_v1'`); err != nil {
			t.Fatal(err)
		}
		if sealed, err := SealLegacyIdentityArchiveGapIfEligible(ctx, db, 9999); err != nil || sealed {
			t.Fatalf("SealLegacyIdentityArchiveGapIfEligible = %t err=%v, want false, nil", sealed, err)
		}
	})

	t.Run("SQL NULL provenance columns in upgrade_operations do not crash Migrate", func(t *testing.T) {
		ctx := context.Background()
		db := seedUpgradedLegacyArchiveDB(t, "pending")
		if _, err := db.Exec(`update upgrade_operations set source_kind = null, source_fingerprint_before = null, source_fingerprint_after = null, backup_manifest_sha256 = null where id = 1`); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("Migrate with NULL provenance columns failed: %v", err)
		}
		exists, err := LegacyIdentityArchiveGapExists(db)
		if err != nil || exists {
			t.Fatalf("NULL provenance must not seal: exists=%t err=%v", exists, err)
		}
		if gap, err := LoadVerifiedLegacyIdentityArchiveGap(ctx, db); err != nil || gap != nil {
			t.Fatalf("LoadVerifiedLegacyIdentityArchiveGap = %+v err=%v", gap, err)
		}
	})

	t.Run("older upgrade_operations table missing legacy_archive_gap_state migrates cleanly", func(t *testing.T) {
		ctx := context.Background()
		db := seedUpgradedLegacyArchiveDB(t, "error")
		if _, err := db.Exec(`drop table upgrade_operations`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`create table upgrade_operations (
			id integer primary key check (id = 1),
			stage text not null,
			domains_done text not null default '[]',
			source_kind text,
			source_version text,
			source_root text,
			source_fingerprint_before text,
			source_fingerprint_after text,
			backup_manifest_sha256 text,
			reconciliation text not null default '{}',
			manual_items text not null default '[]',
			error_code text not null default '',
			error_detail text not null default '',
			created_at_ms integer not null,
			updated_at_ms integer not null
		)`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into upgrade_operations (
			id, stage, domains_done, source_kind, source_version, source_root,
			source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
			created_at_ms, updated_at_ms
		) values (
			1, 'copy_in', '["source_copy"]', 'upgraded-legacy', 'v1.14.10', '/legacy',
			'fp-before', 'fp-after', 'backup-manifest-sha', 1000, 1000
		)`); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(db); err != nil {
			t.Fatalf("Migrate on older upgrade_operations schema failed: %v", err)
		}
		gap, err := LoadVerifiedLegacyIdentityArchiveGap(ctx, db)
		if err != nil || gap == nil || gap.DeletedRefCount != 2 {
			t.Fatalf("LoadVerifiedLegacyIdentityArchiveGap after legacy upgrade_operations migration = %+v err=%v", gap, err)
		}
	})
}

func TestDerivedRebuildFailsClosedWithOrphanedProjectionAfterRefsRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orphaned-projection-rebuild.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	// Seed historical hourly aggregate plus an orphaned canonical projection row
	// whose raw usage_events row and archive refs are both absent.
	for _, stmt := range []string{
		`insert into usage_hourly_aggregate_v1 (
			bucket_ms, model, billing_model, service_tier, failed, calls, updated_at_ms
		) values (3600000, 'gpt-test', 'gpt-test', '', 0, 1, 1000)`,
		`update usage_hourly_aggregate_state set
			status = 'ready', backfill_last_event_id = 1, coverage_event_id = 1,
			target_event_id = 1, processed_events = 1, schema_version = 2
		where aggregate_name = 'hourly_core'`,
		`insert into gateway_usage_identity_projection_v1 (
			usage_event_id, event_hash, request_id, evidence_timestamp_ms,
			api_key_state, api_key_source_hash, credential_state, credential_source_auth_id,
			schema_version, projected_at_ms
		) values (1, 'orphaned-hash-1', 'req-1', 3600000, 'unknown', '', 'unknown', '', 1, 2000)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("seed orphaned projection rebuild fixture (%s): %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture db: %v", err)
	}

	reopened, err := Open(path)
	if err == nil {
		if reopened != nil {
			_ = reopened.Close()
		}
		t.Fatal("expected Open to fail closed when orphaned archived projection exists and derived rebuild is required")
	}
	if !strings.Contains(err.Error(), "historical raw usage events have been archived and deleted") {
		t.Fatalf("error = %q, want historical raw usage events have been archived and deleted", err.Error())
	}
	rawConn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer rawConn.Close()
	var aggregateCount int
	if err := rawConn.QueryRow(`select count(*) from usage_hourly_aggregate_v1`).Scan(&aggregateCount); err != nil {
		t.Fatalf("count hourly aggregate after failed migration: %v", err)
	}
	if aggregateCount != 1 {
		t.Fatalf("hourly aggregate count = %d, want preserved 1 row", aggregateCount)
	}
}
