package upgrade

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	identityprojadapter "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityprojection"
	identityusageadapter "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityusage"
	identityusageapp "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityusage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	identityprojports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/datamigration"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageaggregate"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagearchive"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagecube"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagemonitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagepricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagerollup"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

// TestFullCopyInWithArchivedDeletedRawsUnblocksCanonicalProjectionUsageAndCleanup
// exercises the full Issue #1509 lifecycle end-to-end:
//  1. 1.x source DB with archived+deleted usage_events (raw_deleted_at_ms IS NOT NULL)
//     and retained 1.x usage_events upgrades via Full Copy-In.
//  2. CopyIn seals gateway_usage_identity_legacy_archive_gap bound to upgrade provenance.
//  3. identityprojection.CatchUp converges to ready without "no trusted identity checkpoint".
//  4. Post-upgrade Canonical API Key binding + new events project as mapped;
//     identityusage reports complete/observed for post-upgrade windows and
//     partial/raw_deleted when overlapping the pre-upgrade archived gap.
//  5. Subsequent v2 archive raw cleanup passes validateGatewayIdentityCoverage,
//     and another binding revision change recovers both legacy-gap and v2 archived evidence.
func TestFullCopyInWithArchivedDeletedRawsUnblocksCanonicalProjectionUsageAndCleanup(t *testing.T) {
	ctx := context.Background()
	volume := newLegacyVolume(t)

	const (
		legacyDeletedTS1 = int64(1_700_000_000_000)
		legacyDeletedTS2 = int64(1_700_000_060_000)
		legacyRetainedTS = int64(1_700_010_000_000)
		postUpgradeBind  = int64(1_700_020_000_000)
		postUpgradeEvTS1 = int64(1_700_020_060_000)
		postUpgradeEvTS2 = int64(1_700_020_120_000)
		queryNowMS       = int64(1_700_020_300_000)
	)
	legacyDeletedHash1 := sha256HexForCopyInTest("legacy-deleted-1")
	legacyDeletedHash2 := sha256HexForCopyInTest("legacy-deleted-2")
	legacyRetainedHash := sha256HexForCopyInTest("legacy-retained-3")
	legacyKeyHash := sha256HexForCopyInTest("legacy-client-key")

	const legacyRunID = "11111111111111111111111111111111"
	buildArchiveLine := func(id int64, reqID, evHash string, ts int64, tsISO string, inTok, outTok, totTok int64) string {
		rec := map[string]any{
			"_cpamp_archive_schema_version":    1,
			"_cpamp_archive_event_id":          id,
			"request_id":                       reqID,
			"event_hash":                       evHash,
			"timestamp_ms":                     ts,
			"timestamp":                        tsISO,
			"provider":                         "openai",
			"executor_type":                    "",
			"model":                            "gpt-4o",
			"endpoint":                         "",
			"method":                           "",
			"path":                             "",
			"client_ip":                        "",
			"x_forwarded_for":                  "",
			"user_agent":                       "",
			"auth_type":                        "",
			"auth_index":                       "",
			"source":                           "",
			"source_hash":                      "",
			"api_key_hash":                     legacyKeyHash,
			"account_snapshot":                 "",
			"auth_label_snapshot":              "",
			"auth_file_snapshot":               "",
			"generate":                         nil,
			"stream":                           nil,
			"auth_provider_snapshot":           "",
			"auth_account_id_snapshot":         "",
			"auth_project_id_snapshot":         "",
			"auth_snapshot_at_ms":              0,
			"requested_model":                  "",
			"resolved_model":                   "",
			"response_model":                   "",
			"session_id":                       "",
			"parent_session_id":                "",
			"access_token_sha256":              "",
			"reasoning_effort":                 "",
			"service_tier":                     "",
			"request_service_tier":             "",
			"response_service_tier":            "",
			"cache_input_mode":                 "included_in_input",
			"input_tokens":                     inTok,
			"output_tokens":                    outTok,
			"reasoning_tokens":                 0,
			"cached_tokens":                    0,
			"cache_tokens":                     0,
			"cache_read_tokens":                0,
			"cache_creation_tokens":            0,
			"normalized_uncached_input_tokens": inTok,
			"normalized_total_input_tokens":    inTok,
			"normalized_cache_read_tokens":     0,
			"normalized_cache_creation_tokens": 0,
			"total_tokens":                     totTok,
			"latency_ms":                       10,
			"ttft_ms":                          2,
			"failed":                           0,
			"fail_status_code":                 0,
			"fail_summary":                     "",
			"fail_code":                        "",
			"client_category":                  "",
			"response_metadata":                nil,
			"response_metadata_json":           "",
			"header_quota_recover_at_ms":       0,
			"header_quota_used_percent":        nil,
			"header_quota_plan_type":           "",
			"header_error_kind":                "",
			"header_error_code":                "",
			"header_trace_id":                  "",
			"fail_body":                        "",
			"raw_json":                         "{}",
			"created_at_ms":                    ts,
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal archive record: %v", err)
		}
		return string(raw)
	}
	segLine1 := buildArchiveLine(1, "req-leg-1", legacyDeletedHash1, legacyDeletedTS1, "2023-11-14T22:13:20Z", 10, 5, 15)
	segLine2 := buildArchiveLine(2, "req-leg-2", legacyDeletedHash2, legacyDeletedTS2, "2023-11-14T22:14:20Z", 20, 10, 30)
	rawJSONL := segLine1 + "\n" + segLine2 + "\n"
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write([]byte(rawJSONL)); err != nil {
		t.Fatalf("gzip archive segment: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip archive segment: %v", err)
	}
	segPayload := gzBuf.Bytes()
	segSum := sha256.Sum256(segPayload)
	segSHA := hex.EncodeToString(segSum[:])
	evDigestHasher := sha256.New()
	for _, item := range []struct {
		id   int64
		hash string
	}{
		{1, legacyDeletedHash1},
		{2, legacyDeletedHash2},
	} {
		_, _ = evDigestHasher.Write([]byte(strconv.FormatInt(item.id, 10)))
		_, _ = evDigestHasher.Write([]byte{0})
		_, _ = evDigestHasher.Write([]byte(item.hash))
		_, _ = evDigestHasher.Write([]byte{'\n'})
	}
	evHashDigest := hex.EncodeToString(evDigestHasher.Sum(nil))
	manifestObj := map[string]any{
		"schema_version":      usagearchive.SchemaVersion,
		"format":              usagearchive.FormatGzipJSONLV1,
		"run_id":              legacyRunID,
		"mode":                usagearchive.RunModeRetention,
		"cutoff_timestamp_ms": int64(1700005000000),
		"first_event_id":      int64(1),
		"last_event_id":       int64(2),
		"min_timestamp_ms":    legacyDeletedTS1,
		"max_timestamp_ms":    legacyDeletedTS2,
		"target_event_id":     int64(2),
		"event_count":         int64(2),
		"uncompressed_bytes":  int64(len(rawJSONL)),
		"compressed_bytes":    int64(len(segPayload)),
		"event_hash_digest":   evHashDigest,
		"generated_at_ms":     int64(1700005000200),
		"segments": []map[string]any{{
			"sequence":           1,
			"file_name":          legacyRunID + "/seg-0001.jsonl.gz",
			"first_event_id":     int64(1),
			"last_event_id":      int64(2),
			"min_timestamp_ms":   legacyDeletedTS1,
			"max_timestamp_ms":   legacyDeletedTS2,
			"event_count":        int64(2),
			"uncompressed_bytes": int64(len(rawJSONL)),
			"compressed_bytes":   int64(len(segPayload)),
			"content_sha256":     segSHA,
			"event_hash_digest":  evHashDigest,
		}},
	}
	manifestPayload, err := json.Marshal(manifestObj)
	if err != nil {
		t.Fatalf("marshal archive manifest: %v", err)
	}
	manifestSum := sha256.Sum256(manifestPayload)
	manifestSHA := hex.EncodeToString(manifestSum[:])
	archiveDir := filepath.Join(volume.root, archivesDirName)
	if err := os.MkdirAll(filepath.Join(archiveDir, legacyRunID), 0o755); err != nil {
		t.Fatalf("mkdir usage-archives: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveDir, legacyRunID, "seg-0001.jsonl.gz"), segPayload, 0o600); err != nil {
		t.Fatalf("write archive segment: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveDir, legacyRunID, "manifest.json"), manifestPayload, 0o600); err != nil {
		t.Fatalf("write archive manifest: %v", err)
	}

	// Seed archived+deleted 1.x rows + retained 1.x row into the stopped 1.x source DB.
	srcDB, err := sql.Open("sqlite", volume.databasePath())
	if err != nil {
		t.Fatalf("open 1.x source sqlite: %v", err)
	}
	for _, stmt := range []string{
		`delete from usage_events`,
		`delete from usage_event_identity_ledger`,
	} {
		if _, err := srcDB.Exec(stmt); err != nil {
			_ = srcDB.Close()
			t.Fatalf("reset 1.x source (%s): %v", stmt, err)
		}
	}
	if _, err := srcDB.Exec(`insert into usage_archive_runs (
		id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id,
		event_count, archived_event_count, archived_uncompressed_bytes, archived_compressed_bytes,
		deleted_event_count, last_archived_event_id, last_deleted_event_id,
		manifest_file, manifest_sha256, archive_digest,
		created_at_ms, updated_at_ms, archived_at_ms, verified_at_ms, delete_started_at_ms, completed_at_ms
	) values (
		?, 'retention', 1, 'gzip-jsonl-v1', 'completed', 1700005000000, 2,
		2, 2, ?, ?,
		2, 2, 2,
		?, ?, ?,
		1700005000000, 1700005001000, 1700005000200, 1700005000400, 1700005000450, 1700005001000
	)`, legacyRunID, len(rawJSONL), len(segPayload), legacyRunID+"/manifest.json", manifestSHA, evHashDigest); err != nil {
		_ = srcDB.Close()
		t.Fatalf("seed 1.x archive run: %v", err)
	}
	if _, err := srcDB.Exec(`insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
		content_sha256, event_hash_digest, created_at_ms, verified_at_ms
	) values (
		?, 1, 'verified', ?, 1, 2,
		1700000000000, 1700000060000, 2, ?, ?,
		?, ?, 1700005000000, 1700005000400
	)`, legacyRunID, legacyRunID+"/seg-0001.jsonl.gz", len(rawJSONL), len(segPayload), segSHA, evHashDigest); err != nil {
		_ = srcDB.Close()
		t.Fatalf("seed 1.x archive segment: %v", err)
	}
	if _, err := srcDB.Exec(`insert into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms
	) values (?, null, ?, ?, ?, ?), (?, null, ?, ?, ?, ?), (?, 3, ?, ?, ?, ?)`,
		legacyDeletedHash1, legacyDeletedTS1, legacyDeletedTS1-(legacyDeletedTS1%3_600_000), legacyDeletedTS1, legacyDeletedTS1,
		legacyDeletedHash2, legacyDeletedTS2, legacyDeletedTS2-(legacyDeletedTS2%3_600_000), legacyDeletedTS2, legacyDeletedTS2,
		legacyRetainedHash, legacyRetainedTS, legacyRetainedTS-(legacyRetainedTS%3_600_000), legacyRetainedTS, legacyRetainedTS,
	); err != nil {
		_ = srcDB.Close()
		t.Fatalf("seed 1.x identity ledger: %v", err)
	}
	if _, err := srcDB.Exec(`insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values (?, ?, 1, 1, ?, 1700005000100, 1700005000500), (?, ?, 1, 2, ?, 1700005000100, 1700005000600)`,
		legacyDeletedHash1, legacyRunID, legacyDeletedTS1,
		legacyDeletedHash2, legacyRunID, legacyDeletedTS2,
	); err != nil {
		_ = srcDB.Close()
		t.Fatalf("seed 1.x archive refs: %v", err)
	}
	if _, err := srcDB.Exec(`insert into usage_archive_deleted_coverage_daily (
		utc_day, deleted_event_count, min_timestamp_ms, max_timestamp_ms
	) values (?, 2, ?, ?)`, legacyDeletedTS1/86_400_000, legacyDeletedTS1, legacyDeletedTS2); err != nil {
		_ = srcDB.Close()
		t.Fatalf("seed 1.x deleted coverage daily: %v", err)
	}
	if _, err := srcDB.Exec(`insert into usage_events (
		id, request_id, event_hash, timestamp_ms, timestamp, model, api_key_hash,
		input_tokens, output_tokens, total_tokens, latency_ms, ttft_ms, failed, raw_json, created_at_ms
	) values (3, 'req-legacy-3', ?, ?, '2023-11-15T00:53:20Z', 'gpt-4o', ?, 10, 5, 15, 20, 5, 0, '{}', ?)`,
		legacyRetainedHash, legacyRetainedTS, legacyKeyHash, legacyRetainedTS,
	); err != nil {
		_ = srcDB.Close()
		t.Fatalf("seed 1.x retained usage_events: %v", err)
	}
	if err := srcDB.Close(); err != nil {
		t.Fatalf("close 1.x source sqlite: %v", err)
	}

	// 1. Run real Full Copy-In from the 1.x volume into the v2 target root.
	targetRoot := canonicalTempDir(t)
	options := copyInOptions(volume, targetRoot)
	options.BundleDir = filepath.Join(canonicalTempDir(t), "backup")
	options.Lock = volume.lock(t)

	copyResult, err := CopyIn(ctx, options)
	if err != nil {
		t.Fatalf("CopyIn failed: %v", err)
	}

	// 2. Inspect the published v2 DB with raw sql.Open BEFORE managersqlite.Open
	//    to prove CopyIn itself sealed the legacy archive gap prior to publication.
	rawTargetDB, err := sql.Open("sqlite", copyResult.TargetDatabase)
	if err != nil {
		t.Fatalf("raw open upgraded v2 DB: %v", err)
	}
	preReopenGap, err := managersqlite.LoadVerifiedLegacyIdentityArchiveGap(ctx, rawTargetDB)
	_ = rawTargetDB.Close()
	if err != nil || preReopenGap == nil {
		t.Fatalf("pre-reopen LoadVerifiedLegacyIdentityArchiveGap = %+v, err = %v", preReopenGap, err)
	}
	if preReopenGap.DeletedRefCount != 2 || preReopenGap.MinEventID != 1 || preReopenGap.MaxEventID != 2 {
		t.Fatalf("pre-reopen sealed legacy gap = %+v, want count=2 range=1..2", preReopenGap)
	}

	v2DB, err := managersqlite.Open(copyResult.TargetDatabase)
	if err != nil {
		t.Fatalf("open upgraded v2 DB: %v", err)
	}
	defer func() { _ = v2DB.Close() }()

	gap, err := managersqlite.LoadVerifiedLegacyIdentityArchiveGap(ctx, v2DB)
	if err != nil || gap == nil || *gap != *preReopenGap {
		t.Fatalf("post-reopen LoadVerifiedLegacyIdentityArchiveGap = %+v, err = %v; want %+v", gap, err, preReopenGap)
	}

	// 3. Run canonical projection CatchUp and confirm it settles ready.
	projRepo := identityprojadapter.New(v2DB)
	for i := range 20 {
		res, err := projRepo.CatchUp(ctx, 1, postUpgradeBind+int64(i))
		if err != nil {
			t.Fatalf("initial CatchUp page %d failed: %v", i, err)
		}
		if !res.Pending {
			break
		}
	}
	state, err := projRepo.GetState(ctx)
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if state.Status != "ready" || state.LastError != "" || state.LastProcessedEventID != 3 || state.ProcessedEvents != 1 {
		t.Fatalf("initial upgraded projection state = %+v, want ready last=3 processed=1", state)
	}
	if state.LegacyArchiveGap == nil || state.LegacyArchiveGap.DeletedRefCount != 2 {
		t.Fatalf("state.LegacyArchiveGap = %+v", state.LegacyArchiveGap)
	}

	// 4. Bind a post-upgrade Canonical API Key, record collection start, and ingest v2 events.
	const keyID = identity.APIKeyID("11223344556677889900aabbccddeeff")
	v2KeyHash := sha256HexForCopyInTest("v2-client-key-secret")
	for _, stmt := range []string{
		`insert into gateway_api_key_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
			values ('11223344556677889900aabbccddeeff', 1, 'active', 1700020000000, 1700020000000)`,
		`insert into fresh_client_api_keys (request_id, api_key_id, secret_ciphertext, secret_hash, masked_preview, origin)
			values ('req-key-v2', '11223344556677889900aabbccddeeff', 'cipher', '` + v2KeyHash + `', 'cpamp_…1111', 'workspace')`,
		`insert into gateway_api_key_source_bindings (api_key_id, runtime_identity, api_key_hash, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms, retired_at_ms)
			values ('11223344556677889900aabbccddeeff', 'rt-v2', '` + v2KeyHash + `', '1', 1700020000000, 1700020000000, null)`,
	} {
		if _, err := v2DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed v2 key (%s): %v", stmt, err)
		}
	}
	v2EvHash1 := sha256HexForCopyInTest("v2-event-4")
	v2EvHash2 := sha256HexForCopyInTest("v2-event-5")
	if _, err := v2DB.ExecContext(ctx, `insert into usage_events (
		id, request_id, event_hash, timestamp_ms, timestamp, model, api_key_hash,
		input_tokens, output_tokens, total_tokens, latency_ms, ttft_ms, failed, raw_json, created_at_ms
	) values
		(4, 'req-v2-4', ?, ?, '2023-11-15T03:41:00Z', 'gpt-4o', ?, 100, 50, 150, 10, 2, 0, '{}', ?),
		(5, 'req-v2-5', ?, ?, '2023-11-15T03:42:00Z', 'gpt-4o', ?, 200, 100, 300, 10, 2, 0, '{}', ?)`,
		v2EvHash1, postUpgradeEvTS1, v2KeyHash, postUpgradeEvTS1,
		v2EvHash2, postUpgradeEvTS2, v2KeyHash, postUpgradeEvTS2,
	); err != nil {
		t.Fatalf("insert post-upgrade usage_events: %v", err)
	}
	if _, err := v2DB.ExecContext(ctx, `insert into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms
	) values
		(?, 4, ?, ?, ?, ?),
		(?, 5, ?, ?, ?, ?)`,
		v2EvHash1, postUpgradeEvTS1, postUpgradeEvTS1-(postUpgradeEvTS1%3_600_000), postUpgradeEvTS1, postUpgradeEvTS1,
		v2EvHash2, postUpgradeEvTS2, postUpgradeEvTS2-(postUpgradeEvTS2%3_600_000), postUpgradeEvTS2, postUpgradeEvTS2,
	); err != nil {
		t.Fatalf("insert post-upgrade ledger rows: %v", err)
	}
	for i := range 20 {
		res, err := projRepo.CatchUp(ctx, 2, postUpgradeEvTS2+int64(i))
		if err != nil {
			t.Fatalf("post-upgrade CatchUp page %d failed: %v", i, err)
		}
		if !res.Pending {
			break
		}
	}
	p4, err := projRepo.GetProjectionByEventID(ctx, 4)
	if err != nil || p4 == nil || p4.APIKeyState != identityprojports.StateMapped || p4.APIKeyID == nil || *p4.APIKeyID != string(keyID) {
		t.Fatalf("post-upgrade event 4 projection = %+v err=%v", p4, err)
	}

	// 5. Verify Canonical API Key usage summary & detail queries work cleanly.
	usageRepo := identityusageadapter.New(v2DB)
	if err := usageRepo.MarkCollectionStarted(ctx, legacyDeletedTS1-1000); err != nil {
		t.Fatalf("MarkCollectionStarted: %v", err)
	}
	usageSvc := identityusageapp.New(usageRepo, func() identityusageapp.CollectionPhase {
		return identityusageapp.PhaseRunning
	})
	summary, err := usageSvc.SummaryWindow(ctx, []identity.APIKeyID{keyID}, postUpgradeBind, queryNowMS)
	if err != nil {
		t.Fatalf("SummaryWindow: %v", err)
	}
	if summary.Coverage.State != "complete" || summary.Coverage.Reason != "observed" {
		t.Fatalf("Summary global coverage = %+v, want complete/observed", summary.Coverage)
	}
	if len(summary.Items) != 1 || summary.Items[0].Coverage.State != "complete" || summary.Items[0].Calls != 2 || summary.Items[0].TotalTokens != 450 {
		t.Fatalf("Summary items = %+v, want 1 complete item with 2 calls / 450 tokens", summary.Items)
	}

	// Explicit window strictly post-upgrade -> complete/observed.
	postDetail, err := usageSvc.Detail(ctx, keyID, postUpgradeBind, queryNowMS)
	if err != nil {
		t.Fatalf("post-upgrade Detail: %v", err)
	}
	if postDetail.Coverage.State != "complete" || postDetail.Coverage.Reason != "observed" || postDetail.Totals == nil || postDetail.Totals.Calls != 2 {
		t.Fatalf("post-upgrade Detail = %+v", postDetail)
	}

	// Key bound across the legacy archived range must report partial/raw_deleted honestly.
	const historicalKeyID = identity.APIKeyID("ffeeddccbbaa00998877665544332211")
	histKeyHash := sha256HexForCopyInTest("historical-span-key")
	for _, stmt := range []string{
		`insert into gateway_api_key_identities (id, revision, lifecycle, created_at_ms, updated_at_ms)
			values ('ffeeddccbbaa00998877665544332211', 1, 'active', 1699999000000, 1699999000000)`,
		`insert into fresh_client_api_keys (request_id, api_key_id, secret_ciphertext, secret_hash, masked_preview, origin)
			values ('req-key-hist', 'ffeeddccbbaa00998877665544332211', 'cipher', '` + histKeyHash + `', 'cpamp_…2222', 'adopted')`,
		`insert into gateway_api_key_source_bindings (api_key_id, runtime_identity, api_key_hash, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms, retired_at_ms)
			values ('ffeeddccbbaa00998877665544332211', 'rt-v2', '` + histKeyHash + `', '1', 1699999000000, 1699999000000, null)`,
	} {
		if _, err := v2DB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed historical-span key: %v", err)
		}
	}
	for i := range 20 {
		res, err := projRepo.CatchUp(ctx, 10, queryNowMS+int64(i))
		if err != nil {
			t.Fatalf("CatchUp after second key failed: %v", err)
		}
		if !res.Pending {
			break
		}
	}
	overlapDetail, err := usageSvc.Detail(ctx, historicalKeyID, legacyDeletedTS1-1000, queryNowMS)
	if err != nil {
		t.Fatalf("overlap Detail: %v", err)
	}
	if overlapDetail.Coverage.State != "partial" || overlapDetail.Coverage.Reason != "raw_deleted" {
		t.Fatalf("overlap Detail coverage = %+v, want partial/raw_deleted", overlapDetail.Coverage)
	}

	// 6. Execute a NEW v2 archive run + raw cleanup on retained/v2 events (id <= 4)
	//    and confirm validateGatewayIdentityCoverage passes cleanly.
	markAllDerivedCoverageReadyForArchiveTest(t, v2DB, 5)
	archiveRepo := usagearchive.New(v2DB)
	run, err := archiveRepo.CreateRun(ctx, "v2-run-after-upgrade", postUpgradeEvTS2, queryNowMS)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := archiveRepo.BeginArchive(ctx, run.ID, queryNowMS+1); err != nil {
		t.Fatalf("BeginArchive: %v", err)
	}
	recs, err := archiveRepo.Records(ctx, run.ID, 0, 10, 1<<20)
	if err != nil || len(recs) != 2 {
		t.Fatalf("Records = %d err=%v, want 2 (events 3 and 4)", len(recs), err)
	}
	refs := make([]usagearchive.RecordRef, 0, len(recs))
	for _, rec := range recs {
		refs = append(refs, usagearchive.RecordRef{
			EventID:   rec.EventID,
			EventHash: rec.EventHash,
		})
	}
	if _, err := archiveRepo.RecordSegment(ctx, run.ID, usagearchive.Segment{
		RunID:             run.ID,
		Sequence:          1,
		Status:            usagearchive.SegmentStatusVerified,
		FileName:          "v2-run-after-upgrade/seg-0001.jsonl.gz",
		FirstEventID:      recs[0].EventID,
		LastEventID:       recs[len(recs)-1].EventID,
		MinTimestampMS:    recs[0].TimestampMS,
		MaxTimestampMS:    recs[len(recs)-1].TimestampMS,
		EventCount:        int64(len(recs)),
		UncompressedBytes: 100,
		CompressedBytes:   50,
		ContentSHA256:     sha256HexForCopyInTest("seg-v2"),
		EventHashDigest:   sha256HexForCopyInTest("seg-v2-digest"),
		CreatedAtMS:       queryNowMS + 2,
	}, refs, queryNowMS+2); err != nil {
		t.Fatalf("RecordSegment: %v", err)
	}
	if _, err := archiveRepo.MarkArchived(ctx, run.ID, sha256HexForCopyInTest("archive"), "v2-run-after-upgrade/manifest.json", sha256HexForCopyInTest("manifest"), queryNowMS+3); err != nil {
		t.Fatalf("MarkArchived: %v", err)
	}
	if _, err := archiveRepo.BeginVerification(ctx, run.ID, queryNowMS+4); err != nil {
		t.Fatalf("BeginVerification: %v", err)
	}
	if _, err := archiveRepo.MarkVerified(ctx, run.ID, queryNowMS+5); err != nil {
		t.Fatalf("MarkVerified: %v", err)
	}
	if _, err := archiveRepo.BeginDelete(ctx, run.ID, queryNowMS+6); err != nil {
		t.Fatalf("BeginDelete failed after legacy-gap catch-up: %v", err)
	}
	fileVerifier := func(context.Context, usagearchive.Run, []usagearchive.Segment) (usagearchive.DeleteFileCheck, error) {
		return func(context.Context) error { return nil }, nil
	}
	delRes, err := archiveRepo.DeleteBatch(ctx, run.ID, 10, queryNowMS+7, fileVerifier)
	if err != nil || !delRes.Completed || delRes.Deleted != 2 {
		t.Fatalf("DeleteBatch = %+v err=%v, want completed deleted=2", delRes, err)
	}
	// 7. Advance binding revision again AFTER v2 raw cleanup and confirm CatchUp
	//    verifies both legacy-gap refs (1..2) and v2 archived projections (3..4).
	if _, err := v2DB.ExecContext(ctx, `update gateway_source_binding_revision set revision = revision + 1 where id = 1`); err != nil {
		t.Fatalf("advance binding revision: %v", err)
	}
	for i := range 20 {
		res, err := projRepo.CatchUp(ctx, 2, queryNowMS+100+int64(i))
		if err != nil {
			t.Fatalf("post-v2-archive CatchUp page %d failed: %v", i, err)
		}
		if !res.Pending {
			break
		}
	}
	finalState, err := projRepo.GetState(ctx)
	if err != nil {
		t.Fatalf("final GetState: %v", err)
	}
	if finalState.Status != "ready" || finalState.LastProcessedEventID != 5 || finalState.ProcessedEvents != 3 {
		t.Fatalf("finalState = %+v, want ready last=5 processed=3", finalState)
	}
}

func sha256HexForCopyInTest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func markAllDerivedCoverageReadyForArchiveTest(t *testing.T, db *sql.DB, targetEventID int64) {
	t.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	pricingRev, err := usagepricing.StructureRevision(ctx, tx)
	if err != nil {
		t.Fatalf("usagepricing.StructureRevision: %v", err)
	}
	cubeRev := usagecube.StructureRevisionFromPricing(pricingRev)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	stmts := []struct {
		query string
		args  []any
	}{
		{
			`update usage_data_migrations set status = ?, last_event_id = ?, target_event_id = ? where name = ?`,
			[]any{datamigration.StatusCompleted, targetEventID, targetEventID, datamigration.UsageCacheAccountingMigrationName},
		},
		{
			`update usage_hourly_aggregate_state set status = 'ready', coverage_event_id = ?, backfill_last_event_id = ?, target_event_id = ?`,
			[]any{targetEventID, targetEventID, targetEventID},
		},
		{
			`update usage_pricing_rollup_state set status = 'ready', structure_revision = ?, coverage_event_id = ?, backfill_last_event_id = ?, target_event_id = ? where rollup_name = ?`,
			[]any{pricingRev, targetEventID, targetEventID, targetEventID, usagepricing.RollupName},
		},
		{
			`update usage_analytics_cube_state set status = 'ready', structure_revision = ?, coverage_event_id = ?, backfill_last_event_id = ?, target_event_id = ? where rollup_name = ?`,
			[]any{cubeRev, targetEventID, targetEventID, targetEventID, usagecube.RollupName},
		},
		{
			`update usage_monitoring_rollup_state set status = 'ready', structure_revision = ?, coverage_event_id = ?, backfill_last_event_id = ?, target_event_id = ? where rollup_name = ?`,
			[]any{pricingRev, targetEventID, targetEventID, targetEventID, usagemonitoring.StatsRollupName},
		},
		{
			`update usage_monitoring_rollup_state set status = 'ready', structure_revision = ?, coverage_event_id = ?, backfill_last_event_id = ?, target_event_id = ? where rollup_name = ?`,
			[]any{usageidentity.ModelFormatVersion, targetEventID, targetEventID, targetEventID, usagemonitoring.MetadataRollupName},
		},
		{
			`update usage_monitoring_rollup_state set status = 'ready', structure_revision = ?, coverage_event_id = ?, backfill_last_event_id = ?, target_event_id = ? where rollup_name = ?`,
			[]any{usageidentity.MonitoringProjectionStructureRevision(), targetEventID, targetEventID, targetEventID, usagemonitoring.ProjectionRollupName},
		},
		{
			`update usage_monitoring_rollup_state set status = 'ready', structure_revision = ?, coverage_event_id = ?, backfill_last_event_id = ?, target_event_id = ? where rollup_name = ?`,
			[]any{usageevent.CodexLegacyIdentityEvidenceRevision, targetEventID, targetEventID, targetEventID, usageevent.CodexLegacyIdentityRollupName},
		},
		{
			`update usage_monitoring_search_index_state set ready = 1 where id = 1`,
			nil,
		},
		{
			`insert into usage_rollup_checkpoints (name, last_event_id, updated_at_ms) values (?, ?, 1)
			 on conflict(name) do update set last_event_id = excluded.last_event_id, updated_at_ms = excluded.updated_at_ms`,
			[]any{usagerollup.AccountHistoryCheckpointName, targetEventID},
		},
		{
			`update usage_event_identity_ledger set aggregate_schema_version = 3, aggregate_structure_revision = ?`,
			[]any{usageaggregate.StructureRevision},
		},
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s.query, s.args...); err != nil {
			t.Fatalf("mark derived coverage (%s): %v", s.query, err)
		}
	}
}
