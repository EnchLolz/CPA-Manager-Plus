package quotaobservation

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/resourcepolicy"
	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/quotaobservation"
	sqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func TestReadSnapshotPreventsMixedProjectionAndPolicy(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "snapshot.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	seed := []string{
		`insert into usage_events(id,event_hash,timestamp_ms,timestamp,model,created_at_ms)
		 values (1,'source',100,'2026-01-01T00:00:00Z','model',1)`,
		`insert into gateway_api_key_identities(id,revision,lifecycle,created_at_ms,updated_at_ms)
		 values ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',1,'active',1,1)`,
		`insert into gateway_quota_policies(id,revision,state,enforcement,action,created_at_ms,updated_at_ms)
		 values ('cccccccccccccccccccccccccccccccc',1,'active','observed','notify',1,1)`,
		`insert into gateway_quota_policy_rules(policy_id,metric,limit_value,window_kind,duration_ms,timezone)
		 values ('cccccccccccccccccccccccccccccccc','request',2,'rolling',100,'')`,
		`insert into gateway_api_key_policy_bindings(api_key_id,policy_id,revision,enabled,created_at_ms,updated_at_ms)
		 values ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','cccccccccccccccccccccccccccccccc',1,1,1,1)`,
		`insert into gateway_usage_identity_projection_v1
		 (usage_event_id,event_hash,evidence_timestamp_ms,api_key_state,api_key_id,credential_state,schema_version,projected_at_ms)
		 values (1,'source',100,'mapped','aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','unknown',1,1)`,
		`update gateway_usage_identity_projection_state set status='ready',last_processed_event_id=1,binding_revision=0`,
	}
	for _, statement := range seed {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	repo := New(db)
	writerStarted := make(chan struct{})
	writerDone := make(chan error, 1)
	err = repo.WithSnapshot(ctx, func(v ports.View) error {
		if _, err := v.Source(ctx, 1); err != nil {
			return err
		} // fixes the SQLite snapshot
		go func() {
			close(writerStarted)
			writerDone <- changeConfigAndProjection(ctx, db)
		}()
		<-writerStarted
		state, err := v.State(ctx)
		if err != nil {
			return err
		}
		projection, err := v.Projection(ctx, 1)
		if err != nil {
			return err
		}
		binding, err := v.Binding(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		if err != nil {
			return err
		}
		policy, err := v.Policy(ctx, resourcepolicy.PolicyID("cccccccccccccccccccccccccccccccc"))
		if err != nil {
			return err
		}
		if state.BindingRevision != 0 || projection.APIKeyID == nil ||
			*projection.APIKeyID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" ||
			binding.Revision != 1 || policy.Revision != 1 || policy.Rules[0].LimitValue != 2 {
			t.Errorf("mixed snapshot: state=%+v projection=%+v binding=%+v policy=%+v", state, projection, binding, policy)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-writerDone; err != nil {
		t.Fatal(err)
	}
	err = repo.WithSnapshot(ctx, func(v ports.View) error {
		state, err := v.State(ctx)
		if err != nil {
			return err
		}
		policy, err := v.Policy(ctx, resourcepolicy.PolicyID("cccccccccccccccccccccccccccccccc"))
		if err != nil {
			return err
		}
		if state.BindingRevision != 1 || policy.Revision != 2 || policy.Rules[0].LimitValue != 3 {
			t.Errorf("new snapshot not visible: state=%+v policy=%+v", state, policy)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func changeConfigAndProjection(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, statement := range []string{
		`update gateway_usage_identity_projection_state set binding_revision=1`,
		`update gateway_usage_identity_projection_v1 set api_key_state='unknown',api_key_id=null where usage_event_id=1`,
		`update gateway_quota_policies set revision=2,updated_at_ms=2`,
		`update gateway_quota_policy_rules set limit_value=3`,
		`update gateway_api_key_policy_bindings set revision=2,updated_at_ms=2`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func TestObserveRejectsMissingRawWithinCanonicalWindow(t *testing.T) {
	for _, tt := range []struct {
		name                  string
		missingID, missingAt  int64
		missingKey            any
		missingState          string
		highWater, start, end int64
		wantError             bool
		wantCount             int64
	}{
		{"deleted within window", 1, 100, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "mapped", 2, 1, 201, true, 0},
		{"different key", 1, 100, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "mapped", 2, 1, 201, false, 1},
		{"unmapped", 1, 100, nil, "unknown", 2, 1, 201, false, 1},
		{"before window", 1, 100, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "mapped", 2, 150, 201, false, 1},
		{"exclusive end", 1, 100, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "mapped", 2, 1, 100, false, 0},
		{"beyond high water", 3, 150, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "mapped", 2, 1, 201, false, 1},
		{"after source time", 1, 250, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "mapped", 2, 1, 201, false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, err := sqlite.Open(filepath.Join(t.TempDir(), "archive-window.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, statement := range []string{
				`insert into usage_events(id,event_hash,timestamp_ms,timestamp,model,total_tokens,failed,created_at_ms)
				 values (2,'live',200,'2026-01-01T00:00:00Z','model',5,0,1)`,
				`insert into gateway_usage_identity_projection_v1
				 (usage_event_id,event_hash,evidence_timestamp_ms,api_key_state,api_key_id,credential_state,schema_version,projected_at_ms)
				 values (2,'live',200,'mapped','aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','unknown',1,1)`,
			} {
				if _, err := db.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(`insert into gateway_usage_identity_projection_v1
				(usage_event_id,event_hash,evidence_timestamp_ms,api_key_state,api_key_id,credential_state,schema_version,projected_at_ms)
				values (?,'archived',?,?,?,'unknown',1,1)`, tt.missingID, tt.missingAt, tt.missingState, tt.missingKey); err != nil {
				t.Fatal(err)
			}
			for _, metric := range []resourcepolicy.Metric{resourcepolicy.MetricRequest, resourcepolicy.MetricToken} {
				err := New(db).WithSnapshot(context.Background(), func(v ports.View) error {
					observation, err := v.Observe(context.Background(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", metric, tt.highWater, tt.start, tt.end)
					if tt.wantError {
						if !errors.Is(err, ErrSourceIncomplete) {
							t.Fatalf("%s incomplete historical source: %+v err=%v", metric, observation, err)
						}
						return nil
					}
					if err != nil {
						return err
					}
					if observation.Count != tt.wantCount || metric == resourcepolicy.MetricToken &&
						(observation.TokenSum == nil || *observation.TokenSum != tt.wantCount*5) {
						t.Fatalf("%s unaffected observation: %+v", metric, observation)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestObserveRespectsSealedLegacyArchiveGapBoundary(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "legacy-gap-quota.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const (
		postUpgradeKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		overlapKey     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	for _, stmt := range []string{
		`insert into upgrade_operations (
			id, stage, last_forward_stage, revision, domains_done, source_kind, source_version,
			source_root, source_fingerprint_before, source_fingerprint_after, backup_manifest_sha256,
			reconciliation, verification, manual_items, error_code, error_detail, created_at_ms, updated_at_ms
		) values (
			1, 'complete', 'complete', 1, '["source_copy"]', 'upgraded-legacy', 'v1.14.10',
			'/legacy', 'fp-before', 'fp-after', 'backup-sha', '{}', '{}', '[]', '', '', 100, 100
		)`,
		`insert into usage_archive_runs (
			id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
			event_count, created_at_ms, updated_at_ms
		) values ('legacy-run', 'retention', 1, 'gzip-jsonl-v1', 'completed', 500, 1, 1, 100, 150)`,
		`insert into usage_archive_segments (
			run_id, sequence, status, file_name, first_event_id, last_event_id,
			min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
			content_sha256, event_hash_digest, created_at_ms
		) values ('legacy-run', 1, 'verified', 'seg-1.jsonl.gz', 1, 1, 100, 100, 1, 10, 5, 'sha', 'dig', 100)`,
		`insert into usage_event_identity_ledger (event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms)
			values ('legacy-del-1', null, 100, 0, 100, 150)`,
		`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
			values ('legacy-del-1', 'legacy-run', 1, 1, 100, 120, 140)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed legacy archive (%s): %v", stmt, err)
		}
	}
	if sealed, err := sqlite.SealLegacyIdentityArchiveGapIfEligible(ctx, db, 160); err != nil || !sealed {
		t.Fatalf("SealLegacyIdentityArchiveGapIfEligible = %t, err = %v", sealed, err)
	}

	for _, stmt := range []string{
		`insert into gateway_api_key_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
			values ('` + postUpgradeKey + `', 1, 'active', 200, 200), ('` + overlapKey + `', 1, 'active', 50, 50)`,
		`insert into gateway_api_key_source_bindings (api_key_id, runtime_identity, api_key_hash, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms, retired_at_ms)
			values
				('` + postUpgradeKey + `', 'rt-1', 'hash-post', '1', 200, 200, null),
				('` + overlapKey + `', 'rt-1', 'hash-overlap', '1', 50, 50, null)`,
		`insert into usage_events (id, event_hash, timestamp_ms, timestamp, model, total_tokens, failed, created_at_ms)
			values
				(2, 'post-ev-2', 250, '2026-01-01T00:00:00Z', 'gpt-4o', 12, 0, 250),
				(3, 'overlap-ev-3', 260, '2026-01-01T00:00:01Z', 'gpt-4o', 7, 0, 260)`,
		`insert into gateway_usage_identity_projection_v1
			(usage_event_id, event_hash, evidence_timestamp_ms, api_key_state, api_key_id, credential_state, schema_version, projected_at_ms)
			values
				(2, 'post-ev-2', 250, 'mapped', '` + postUpgradeKey + `', 'unknown', 1, 250),
				(3, 'overlap-ev-3', 260, 'mapped', '` + overlapKey + `', 'unknown', 1, 260)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed post-upgrade data (%s): %v", stmt, err)
		}
	}

	// Post-upgrade key bound strictly after legacy deleted ref succeeds even when quota window starts at 0.
	if err := New(db).WithSnapshot(ctx, func(v ports.View) error {
		obs, err := v.Observe(ctx, postUpgradeKey, resourcepolicy.MetricToken, 3, 0, 300)
		if err != nil {
			return err
		}
		if obs.Count != 1 || obs.TokenSum == nil || *obs.TokenSum != 12 {
			t.Fatalf("post-upgrade key observation = %+v, want count=1 tokens=12", obs)
		}
		return nil
	}); err != nil {
		t.Fatalf("post-upgrade key Observe failed: %v", err)
	}

	// Key whose binding interval AND quota window overlap the unprojected legacy deleted ref must fail closed.
	if err := New(db).WithSnapshot(ctx, func(v ports.View) error {
		_, err := v.Observe(ctx, overlapKey, resourcepolicy.MetricRequest, 3, 0, 300)
		if !errors.Is(err, ErrSourceIncomplete) {
			t.Fatalf("overlapping legacy gap Observe error = %v, want ErrSourceIncomplete", err)
		}
		// Window strictly after legacy deleted ref still succeeds.
		obs, err := v.Observe(ctx, overlapKey, resourcepolicy.MetricRequest, 3, 200, 300)
		if err != nil {
			return err
		}
		if obs.Count != 1 {
			t.Fatalf("post-gap window observation = %+v, want count=1", obs)
		}
		return nil
	}); err != nil {
		t.Fatalf("overlap key Observe check failed: %v", err)
	}

	// A binding using retired_at_ms = 0 as an active sentinel (matching mapper.go)
	// must also fail closed when overlapping the legacy archive gap.
	if _, err := db.Exec(`update gateway_api_key_source_bindings set retired_at_ms = 0 where api_key_id = ?`, overlapKey); err != nil {
		t.Fatal(err)
	}
	if err := New(db).WithSnapshot(ctx, func(v ports.View) error {
		_, err := v.Observe(ctx, overlapKey, resourcepolicy.MetricRequest, 3, 0, 300)
		if !errors.Is(err, ErrSourceIncomplete) {
			t.Fatalf("retired_at_ms=0 overlapping legacy gap Observe error = %v, want ErrSourceIncomplete", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("retired_at_ms=0 Observe check failed: %v", err)
	}
	if _, err := db.Exec(`update gateway_api_key_source_bindings set retired_at_ms = null where api_key_id = ?`, overlapKey); err != nil {
		t.Fatal(err)
	}

	// Inserting a spurious unknown projection row for the sealed legacy ref must
	// NOT hide the legacy archive gap from quota observation.
	if _, err := db.Exec(`insert into gateway_usage_identity_projection_v1 (
		usage_event_id, event_hash, request_id, evidence_timestamp_ms,
		api_key_state, api_key_source_hash, credential_state, credential_source_auth_id,
		schema_version, projected_at_ms
	) values (1, 'legacy-del-1', '', 100, 'unknown', '', 'unknown', '', 1, 200)`); err != nil {
		t.Fatalf("insert spurious unknown projection: %v", err)
	}
	if err := New(db).WithSnapshot(ctx, func(v ports.View) error {
		_, err := v.Observe(ctx, overlapKey, resourcepolicy.MetricRequest, 3, 0, 300)
		if !errors.Is(err, ErrSourceIncomplete) {
			t.Fatalf("spurious unknown projection Observe error = %v, want ErrSourceIncomplete", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("spurious unknown projection Observe check failed: %v", err)
	}
	if _, err := db.Exec(`delete from gateway_usage_identity_projection_v1 where usage_event_id = 1`); err != nil {
		t.Fatal(err)
	}

	// Removing the sole sealed archive ref while keeping the seal intact must
	// still fail closed with ErrSourceIncomplete on an overlapping window.
	if _, err := db.Exec(`delete from usage_archive_event_refs where event_hash = 'legacy-del-1'`); err != nil {
		t.Fatal(err)
	}
	if err := New(db).WithSnapshot(ctx, func(v ports.View) error {
		_, err := v.Observe(ctx, overlapKey, resourcepolicy.MetricRequest, 3, 0, 300)
		if !errors.Is(err, ErrSourceIncomplete) {
			t.Fatalf("missing sealed ref Observe error = %v, want ErrSourceIncomplete", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("missing sealed ref Observe check failed: %v", err)
	}

	// Restoring the unprojected deleted ref and deleting the legacy archive gap
	// row must STILL fail closed with ErrSourceIncomplete.
	if _, err := db.Exec(`insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
		values ('legacy-del-1', 'legacy-run', 1, 1, 100, 120, 140)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`delete from gateway_usage_identity_legacy_archive_gap where id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := New(db).WithSnapshot(ctx, func(v ports.View) error {
		_, err := v.Observe(ctx, overlapKey, resourcepolicy.MetricRequest, 3, 0, 300)
		if !errors.Is(err, ErrSourceIncomplete) {
			t.Fatalf("deleted gap row with unprojected ref Observe error = %v, want ErrSourceIncomplete", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("deleted gap row Observe check failed: %v", err)
	}

	// Losing BOTH the seal row and the archive ref while upgrade_operations
	// retains legacy_archive_gap_state = 'sealed' must still fail closed.
	if _, err := db.Exec(`delete from usage_archive_event_refs where event_hash = 'legacy-del-1'`); err != nil {
		t.Fatal(err)
	}
	if err := New(db).WithSnapshot(ctx, func(v ports.View) error {
		_, err := v.Observe(ctx, overlapKey, resourcepolicy.MetricRequest, 3, 0, 300)
		if !errors.Is(err, ErrSourceIncomplete) {
			t.Fatalf("missing both seal and ref with sealed marker Observe error = %v, want ErrSourceIncomplete", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("missing both seal and ref Observe check failed: %v", err)
	}
}
