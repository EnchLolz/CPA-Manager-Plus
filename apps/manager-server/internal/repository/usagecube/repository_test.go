package usagecube

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/modelprice"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
)

func openCubeTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "cube.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func cubeHash(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

func TestCubeAdvanceRebuildAndStreamDecodeBoundaries(t *testing.T) {
	db := openCubeTestDB(t)
	ctx := context.Background()
	prices := modelprice.New(db)
	if err := prices.ReplaceAll(ctx, map[string]model.ModelPrice{
		"gpt-5": {
			Prompt: 1,
			ContextTiers: []model.ModelPriceContextTier{
				{ThresholdTokens: 100, Prompt: 2, PromptConfigured: true},
			},
		},
	}); err != nil {
		t.Fatalf("save model prices: %v", err)
	}

	baseMS := int64(1_800_000_000_000)
	bucketMS := baseMS - baseMS%hourMS
	events := []model.UsageEvent{
		{
			// Valid stream decode: stream=1, ttft=200, latency=1200, output=50 -> decode=1000
			EventHash:            cubeHash("e1"),
			TimestampMS:          bucketMS + 1000,
			Timestamp:            "2027-01-15T08:00:01Z",
			Provider:             "openai",
			AuthProviderSnapshot: "openai",
			Model:                "gpt-5",
			RequestedModel:       "gpt-5",
			ResolvedModel:        "gpt-5",
			ServiceTier:          "priority",
			APIKeyHash:           cubeHash("key-1"),
			AuthFileSnapshot:     "auth-a.json",
			InputTokens:          150,
			OutputTokens:         50,
			TotalTokens:          200,
			LatencyMS:            new(int64(1200)),
			TTFTMS:               new(int64(200)),
			Stream:               new(true),
			CreatedAtMS:          bucketMS + 1000,
		},
		{
			// Boundary: stream=0 must NOT count toward stream_calls/decode
			EventHash:            cubeHash("e2"),
			TimestampMS:          bucketMS + 2000,
			Timestamp:            "2027-01-15T08:00:02Z",
			Provider:             "openai",
			AuthProviderSnapshot: "openai",
			Model:                "gpt-5",
			RequestedModel:       "gpt-5",
			ResolvedModel:        "gpt-5",
			ServiceTier:          "priority",
			APIKeyHash:           cubeHash("key-1"),
			AuthFileSnapshot:     "auth-a.json",
			InputTokens:          150,
			OutputTokens:         40,
			TotalTokens:          190,
			LatencyMS:            new(int64(1000)),
			TTFTMS:               new(int64(100)),
			Stream:               new(false),
			CreatedAtMS:          bucketMS + 2000,
		},
		{
			// Boundary: stream=1, ttft=0 -> counts stream_calls, NOT ttft/decode
			EventHash:            cubeHash("e3"),
			TimestampMS:          bucketMS + 3000,
			Timestamp:            "2027-01-15T08:00:03Z",
			Provider:             "openai",
			AuthProviderSnapshot: "openai",
			Model:                "gpt-5",
			RequestedModel:       "gpt-5",
			ResolvedModel:        "gpt-5",
			ServiceTier:          "priority",
			APIKeyHash:           cubeHash("key-1"),
			AuthFileSnapshot:     "auth-a.json",
			InputTokens:          150,
			OutputTokens:         30,
			TotalTokens:          180,
			LatencyMS:            new(int64(500)),
			TTFTMS:               new(int64(0)),
			Stream:               new(true),
			CreatedAtMS:          bucketMS + 3000,
		},
		{
			// Boundary: stream=1, latency <= ttft -> counts stream_calls/ttft, NOT decode
			EventHash:            cubeHash("e4"),
			TimestampMS:          bucketMS + 4000,
			Timestamp:            "2027-01-15T08:00:04Z",
			Provider:             "openai",
			AuthProviderSnapshot: "openai",
			Model:                "gpt-5",
			RequestedModel:       "gpt-5",
			ResolvedModel:        "gpt-5",
			ServiceTier:          "priority",
			APIKeyHash:           cubeHash("key-1"),
			AuthFileSnapshot:     "auth-a.json",
			InputTokens:          150,
			OutputTokens:         20,
			TotalTokens:          170,
			LatencyMS:            new(int64(300)),
			TTFTMS:               new(int64(300)),
			Stream:               new(true),
			CreatedAtMS:          bucketMS + 4000,
		},
		{
			// Boundary: stream=1, output=0 -> counts stream_calls/ttft, NOT decode
			EventHash:            cubeHash("e5"),
			TimestampMS:          bucketMS + 5000,
			Timestamp:            "2027-01-15T08:00:05Z",
			Provider:             "openai",
			AuthProviderSnapshot: "openai",
			Model:                "gpt-5",
			RequestedModel:       "gpt-5",
			ResolvedModel:        "gpt-5",
			ServiceTier:          "priority",
			APIKeyHash:           cubeHash("key-1"),
			AuthFileSnapshot:     "auth-a.json",
			InputTokens:          150,
			OutputTokens:         0,
			TotalTokens:          150,
			LatencyMS:            new(int64(900)),
			TTFTMS:               new(int64(100)),
			Stream:               new(true),
			CreatedAtMS:          bucketMS + 5000,
		},
	}
	if _, err := usageevent.New(db).InsertBatch(ctx, events); err != nil {
		t.Fatalf("insert events: %v", err)
	}

	repo := New(db)
	// Incremental catch-up with batch size 2 across 5 events.
	for step := range 10 {
		res, err := repo.CatchUp(ctx, 2, bucketMS+10_000+int64(step))
		if err != nil {
			t.Fatalf("catch up step %d: %v", step, err)
		}
		if !res.Pending {
			break
		}
	}

	// Repeating CatchUp when ready must be a no-op (idempotent).
	idle, err := repo.CatchUp(ctx, 2, bucketMS+20_000)
	if err != nil || idle.Processed != 0 || idle.Pending {
		t.Fatalf("idle CatchUp = %#v, %v", idle, err)
	}

	got, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if !got.Coverage.Ready || got.Coverage.WatermarkEventID != 5 || !got.Coverage.MinBucketMS.Valid || got.Coverage.MinBucketMS.Int64 != bucketMS {
		t.Fatalf("coverage = %#v", got.Coverage)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("rows len = %d, want 1: %#v", len(got.Rows), got.Rows)
	}
	row := got.Rows[0]
	if row.Calls != 5 ||
		row.ContextThresholdTokens != 100 ||
		row.StreamCalls != 4 ||
		row.TTFTSamples != 4 ||
		row.TTFTSumMS != 700 ||
		row.LatencySamples != 5 ||
		row.LatencySumMS != 3900 ||
		row.StreamOutputTokens != 50 ||
		row.StreamDecodeMSSum != 1000 {
		t.Fatalf("cube row = %#v", row)
	}

	// Rebuild produces identical metrics without double counting.
	if err := repo.Rebuild(ctx); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	rebuilt, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRange after rebuild: %v", err)
	}
	if len(rebuilt.Rows) != 1 || rebuilt.Rows[0] != row {
		t.Fatalf("rebuilt row = %#v, want %#v", rebuilt.Rows, row)
	}

	if _, err := db.ExecContext(ctx, `insert into usage_archive_runs (
		id, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms
	) values ('run-1', 1, 'jsonl.gz', 'completed', ?, 1, 1, 100, 200)`, events[0].TimestampMS); err != nil {
		t.Fatalf("insert archive run: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
		content_sha256, event_hash_digest, created_at_ms
	) values ('run-1', 1, 'verified', 'seg-1.jsonl.gz', 1, 1, ?, ?, 1, 10, 10, 'sha', 'digest', 100)`,
		events[0].TimestampMS, events[0].TimestampMS); err != nil {
		t.Fatalf("insert archive segment: %v", err)
	}
	// Simulate an archived deleted raw event: explicit Rebuild must fail closed,
	// while CatchUp after a used pricing structure change performs a retained-safe
	// revision migration with HistoricalBandingPartial disclosed.
	if _, err := db.ExecContext(ctx, `insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values (?, 'run-1', 1, 1, ?, 100, 200)`, events[0].EventHash, events[0].TimestampMS); err != nil {
		t.Fatalf("insert archive ref: %v", err)
	}
	if err := repo.Rebuild(ctx); !errors.Is(err, ErrRetainedCubeHistoryIncomplete) {
		t.Fatalf("Rebuild after raw delete err = %v, want %v", err, ErrRetainedCubeHistoryIncomplete)
	}
	if _, err := db.ExecContext(ctx, `update model_price_context_tiers set threshold_tokens = 50 where model = 'gpt-5'`); err != nil {
		t.Fatalf("update model price context tier: %v", err)
	}
	migrated, err := repo.CatchUp(ctx, 10, bucketMS+30_000)
	if err != nil {
		t.Fatalf("CatchUp retained-safe revision migration err = %v", err)
	}
	if migrated.Pending {
		t.Fatalf("CatchUp migrated pending = true, want false: %#v", migrated)
	}
	afterMigration, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRange after retained-safe migration: %v", err)
	}
	if !afterMigration.Coverage.Ready || !afterMigration.Coverage.HistoricalBandingPartial {
		t.Fatalf("coverage after migration = %#v, want Ready=true HistoricalBandingPartial=true", afterMigration.Coverage)
	}
	if len(afterMigration.Rows) != 1 || afterMigration.Rows[0].Calls != row.Calls || afterMigration.Rows[0].StreamOutputTokens != row.StreamOutputTokens {
		t.Fatalf("rows after migration = %#v, want preserved row %#v", afterMigration.Rows, row)
	}
}

func TestCubeUpgradedArchivedDBBaselineFloor(t *testing.T) {
	db := openCubeTestDB(t)
	ctx := context.Background()
	bucketMS := int64(1_800_000_000_000)
	bucketMS -= bucketMS % hourMS

	// Simulate an already-archived pre-cube DB: events 1..2 were archived and deleted,
	// cube state still has structure_revision == '', and live event 3 remains.
	if _, err := db.ExecContext(ctx, `insert into usage_archive_runs (
		id, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms
	) values ('run-pre', 1, 'jsonl.gz', 'deleted', ?, 2, 2, 100, 200)`, bucketMS-hourMS); err != nil {
		t.Fatalf("insert archive run: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
		content_sha256, event_hash_digest, created_at_ms
	) values ('run-pre', 1, 'verified', 'seg-1.jsonl.gz', 1, 2, ?, ?, 2, 10, 10, 'sha', 'digest', 100)`,
		bucketMS-2*hourMS, bucketMS-hourMS); err != nil {
		t.Fatalf("insert archive segment: %v", err)
	}
	if _, err := db.ExecContext(ctx, `pragma foreign_keys = off`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values
		('deleted-hash-1', 'run-pre', 1, 1, ?, 100, 200),
		('deleted-hash-2', 'run-pre', 1, 2, ?, 100, 200)`, bucketMS-2*hourMS, bucketMS-hourMS); err != nil {
		t.Fatalf("insert archive refs: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert into usage_events (
		id, event_hash, timestamp_ms, timestamp, model, provider,
		input_tokens, output_tokens, total_tokens, failed, client_category, created_at_ms
	) values (3, '3333333333333333333333333333333333333333333333333333333333333333', ?, '2027-01-15T08:00:05Z', 'gpt-4o', 'openai', 100, 25, 125, 0, 'claude-code', ?)`,
		bucketMS+5000, bucketMS+5000); err != nil {
		t.Fatalf("insert live event: %v", err)
	}

	repo := New(db)
	res, err := repo.CatchUp(ctx, 10, bucketMS+10_000)
	if err != nil {
		t.Fatalf("CatchUp upgraded archived DB: %v", err)
	}
	if res.Pending || res.Processed != 1 || res.CoverageEventID != 3 {
		t.Fatalf("CatchUp result = %#v, want Pending=false Processed=1 CoverageEventID=3", res)
	}

	queried, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if !queried.Coverage.Ready ||
		!queried.Coverage.PreCubeDeletedHistory ||
		queried.Coverage.BaselineFloorEventID != 2 ||
		queried.Coverage.HistoricalBandingPartial {
		t.Fatalf("coverage = %#v, want Ready=true PreCubeDeletedHistory=true BaselineFloorEventID=2 HistoricalBandingPartial=false", queried.Coverage)
	}
	if len(queried.Rows) != 1 || queried.Rows[0].Calls != 1 || queried.Rows[0].OutputTokens != 25 {
		t.Fatalf("rows = %#v, want 1 live row", queried.Rows)
	}
}

func TestCubeQueryRangeReadinessAndClearingRebuildingVisibility(t *testing.T) {
	db := openCubeTestDB(t)
	ctx := context.Background()
	bucketMS := int64(1_800_000_000_000)
	bucketMS -= bucketMS % hourMS

	evRepo := usageevent.New(db)
	if _, err := evRepo.InsertBatch(ctx, []model.UsageEvent{{
		EventHash:      "1111111111111111111111111111111111111111111111111111111111111111",
		TimestampMS:    bucketMS + 1000,
		Timestamp:      "2027-01-15T08:00:01Z",
		Model:          "gpt-4o",
		AnalyticsModel: "gpt-4o",
		Provider:       "openai",
		InputTokens:    100,
		OutputTokens:   20,
		TotalTokens:    120,
		ClientCategory: "codex-cli",
		CreatedAtMS:    bucketMS + 1000,
	}}); err != nil {
		t.Fatalf("insert ev 1: %v", err)
	}
	repo := New(db)
	if _, err := repo.CatchUp(ctx, 10, bucketMS+2000); err != nil {
		t.Fatalf("initial CatchUp: %v", err)
	}
	readyRes, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRange ready: %v", err)
	}
	if !readyRes.Coverage.Ready || len(readyRes.Rows) != 1 {
		t.Fatalf("ready QueryRange = %#v", readyRes)
	}

	// Insert a new live event without running CatchUp: QueryRange must report Ready=false.
	if _, err := evRepo.InsertBatch(ctx, []model.UsageEvent{{
		EventHash:      "2222222222222222222222222222222222222222222222222222222222222222",
		TimestampMS:    bucketMS + 3000,
		Timestamp:      "2027-01-15T08:00:03Z",
		Model:          "gpt-4o",
		AnalyticsModel: "gpt-4o",
		Provider:       "openai",
		InputTokens:    100,
		OutputTokens:   20,
		TotalTokens:    120,
		ClientCategory: "codex-cli",
		CreatedAtMS:    bucketMS + 3000,
	}}); err != nil {
		t.Fatalf("insert ev 2: %v", err)
	}
	staleRes, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRange stale: %v", err)
	}
	if staleRes.Coverage.Ready || staleRes.Coverage.TargetEventID != 2 || staleRes.Coverage.WatermarkEventID != 1 {
		t.Fatalf("stale coverage = %#v, want Ready=false TargetEventID=2 WatermarkEventID=1", staleRes.Coverage)
	}

	// Clearing and rebuilding states must return empty Rows and Ready=false.
	for _, status := range []string{"clearing", "rebuilding"} {
		if _, err := db.ExecContext(ctx, `update usage_analytics_cube_state set status = ? where rollup_name = ?`, status, RollupName); err != nil {
			t.Fatalf("set status %s: %v", status, err)
		}
		res, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
		if err != nil {
			t.Fatalf("QueryRange %s: %v", status, err)
		}
		if res.Coverage.Ready || len(res.Rows) != 0 {
			t.Fatalf("QueryRange(%s) = Ready:%v len(Rows):%d, want Ready:false len(Rows):0", status, res.Coverage.Ready, len(res.Rows))
		}
	}
}

func TestCubeProviderNormalizationAndConflictingFailedFilters(t *testing.T) {
	db := openCubeTestDB(t)
	ctx := context.Background()
	bucketMS := int64(1_800_000_000_000)
	bucketMS -= bucketMS % hourMS

	evRepo := usageevent.New(db)
	if _, err := evRepo.InsertBatch(ctx, []model.UsageEvent{
		{
			EventHash:            cubeHash("prov-norm-1"),
			TimestampMS:          bucketMS + 1000,
			Timestamp:            "2027-01-15T08:00:01Z",
			Model:                "gpt-4o",
			AnalyticsModel:       "gpt-4o",
			Provider:             " OpenAI ",
			AuthProviderSnapshot: " OpenAI ",
			InputTokens:          100,
			OutputTokens:         20,
			TotalTokens:          120,
			Failed:               false,
			CreatedAtMS:          bucketMS + 1000,
		},
		{
			EventHash:            cubeHash("prov-norm-2"),
			TimestampMS:          bucketMS + 2000,
			Timestamp:            "2027-01-15T08:00:02Z",
			Model:                "gpt-4o",
			AnalyticsModel:       "gpt-4o",
			Provider:             "openai",
			AuthProviderSnapshot: "openai",
			InputTokens:          50,
			OutputTokens:         0,
			TotalTokens:          50,
			Failed:               true,
			CreatedAtMS:          bucketMS + 2000,
		},
	}); err != nil {
		t.Fatalf("insert events: %v", err)
	}

	repo := New(db)
	if _, err := repo.CatchUp(ctx, 10, bucketMS+5000); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}

	res, err := repo.QueryRange(ctx, Filter{
		FromMS:        bucketMS,
		ToMS:          bucketMS + hourMS,
		Providers:     []string{"  OpenAI "},
		IncludeFailed: true,
	})
	if err != nil {
		t.Fatalf("QueryRange(mixed provider): %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("rows len = %d, want 2: %#v", len(res.Rows), res.Rows)
	}
	for _, row := range res.Rows {
		if row.Provider != "openai" {
			t.Fatalf("provider = %q, want openai", row.Provider)
		}
	}

	conflict, err := repo.QueryRange(ctx, Filter{
		FromMS:        bucketMS,
		ToMS:          bucketMS + hourMS,
		IncludeFailed: false,
		FailedOnly:    true,
	})
	if err != nil {
		t.Fatalf("QueryRange(conflicting failed filters): %v", err)
	}
	if len(conflict.Rows) != 0 {
		t.Fatalf("conflicting failed filters returned %d rows, want 0", len(conflict.Rows))
	}
}

func TestCubeUpgradedArchivedDBAggregatesSurvivingLiveEventsBelowMaxDeletedID(t *testing.T) {
	db := openCubeTestDB(t)
	ctx := context.Background()
	liveBucketMS := int64(1_800_000_000_000)
	liveBucketMS -= liveBucketMS % hourMS
	olderArchivedMS := liveBucketMS - 72*hourMS

	// Simulate an upgraded DB where live events id=1..3 have recent timestamps,
	// while imported older events id=4..6 were archived and deleted (maxDeletedID=6).
	if _, err := db.ExecContext(ctx, `insert into usage_archive_runs (
		id, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms
	) values ('run-imported-old', 1, 'jsonl.gz', 'deleted', ?, 6, 3, 100, 200)`, olderArchivedMS+hourMS); err != nil {
		t.Fatalf("insert archive run: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert into usage_archive_segments (
		run_id, sequence, status, file_name, first_event_id, last_event_id,
		min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes,
		content_sha256, event_hash_digest, created_at_ms
	) values ('run-imported-old', 1, 'verified', 'seg-1.jsonl.gz', 4, 6, ?, ?, 3, 30, 30, 'sha', 'digest', 100)`,
		olderArchivedMS, olderArchivedMS+2000); err != nil {
		t.Fatalf("insert archive segment: %v", err)
	}
	if _, err := db.ExecContext(ctx, `pragma foreign_keys = off`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	if _, err := db.ExecContext(ctx, `insert into usage_archive_event_refs (
		event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms
	) values
		('deleted-hash-4', 'run-imported-old', 1, 4, ?, 100, 200),
		('deleted-hash-5', 'run-imported-old', 1, 5, ?, 100, 200),
		('deleted-hash-6', 'run-imported-old', 1, 6, ?, 100, 200)`,
		olderArchivedMS, olderArchivedMS+1000, olderArchivedMS+2000); err != nil {
		t.Fatalf("insert archive refs: %v", err)
	}
	for id := int64(1); id <= 3; id++ {
		if _, err := db.ExecContext(ctx, `insert into usage_events (
			id, event_hash, timestamp_ms, timestamp, model, provider,
			input_tokens, output_tokens, total_tokens, failed, client_category, created_at_ms
		) values (?, ?, ?, '2027-01-15T08:00:05Z', 'gpt-4o', 'openai', 100, 25, 125, 0, 'claude-code', ?)`,
			id, cubeHash("live-below-floor-"+string(rune('0'+id))), liveBucketMS+id*1000, liveBucketMS+id*1000); err != nil {
			t.Fatalf("insert live event %d: %v", id, err)
		}
	}

	repo := New(db)
	totalProcessed := 0
	for step := range 5 {
		res, err := repo.CatchUp(ctx, 2, liveBucketMS+10_000+int64(step)*1000)
		if err != nil {
			t.Fatalf("CatchUp step %d: %v", step, err)
		}
		totalProcessed += res.Processed
		if !res.Pending && !res.ContinueSoon {
			break
		}
	}
	if totalProcessed != 3 {
		t.Fatalf("totalProcessed = %d, want 3 surviving live events", totalProcessed)
	}

	state, err := repo.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Status != "ready" || state.BaselineFloorEventID != 6 || state.CoverageEventID != 6 || state.TargetEventID != 6 {
		t.Fatalf("state = %#v, want ready with BaselineFloorEventID=6 CoverageEventID=6 TargetEventID=6", state)
	}

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	queried, err := repo.QueryRangeTx(ctx, tx, Filter{FromMS: liveBucketMS, ToMS: liveBucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRangeTx: %v", err)
	}
	if !queried.Coverage.Ready || !queried.Coverage.PreCubeDeletedHistory || queried.Coverage.BaselineFloorEventID != 6 {
		t.Fatalf("coverage = %#v, want Ready=true PreCubeDeletedHistory=true BaselineFloorEventID=6", queried.Coverage)
	}
	if len(queried.Rows) != 1 || queried.Rows[0].Calls != 3 || queried.Rows[0].OutputTokens != 75 {
		t.Fatalf("rows = %#v, want 1 bucket aggregating all 3 live events (calls=3, output=75)", queried.Rows)
	}

	// Rebuild must still fail closed after archive deletion without mutating cube state.
	if err := repo.Rebuild(ctx); !errors.Is(err, ErrRetainedCubeHistoryIncomplete) {
		t.Fatalf("Rebuild err = %v, want ErrRetainedCubeHistoryIncomplete", err)
	}
}

func TestCubeMaterializesLongContextAndGeminiStreamReasoningTokens(t *testing.T) {
	db := openCubeTestDB(t)
	ctx := context.Background()
	bucketMS := int64(1_800_000_000_000)
	bucketMS -= bucketMS % hourMS

	streamTrue := true
	lat2500 := int64(2500)
	ttft500 := int64(500)
	lat1200 := int64(1200)
	ttft200 := int64(200)

	evRepo := usageevent.New(db)
	if _, err := evRepo.InsertBatch(ctx, []model.UsageEvent{
		{
			EventHash:                     cubeHash("long-ctx-1"),
			TimestampMS:                   bucketMS + 1000,
			Timestamp:                     "2027-01-15T08:00:01Z",
			Model:                         "gpt-5.4",
			AnalyticsModel:                "gpt-5.4",
			Provider:                      "openai",
			InputTokens:                   300_000,
			OutputTokens:                  10_000,
			CachedTokens:                  50_000,
			CacheReadTokens:               20_000,
			CacheCreationTokens:           5_000,
			NormalizedTotalInputTokens:    300_000,
			NormalizedUncachedInputTokens: 275_000,
			NormalizedCacheReadTokens:     20_000,
			NormalizedCacheCreationTokens: 5_000,
			TotalTokens:                   310_000,
			CreatedAtMS:                   bucketMS + 1000,
		},
		{
			EventHash:       cubeHash("gemini-both"),
			TimestampMS:     bucketMS + 2000,
			Timestamp:       "2027-01-15T08:00:02Z",
			Model:           "gemini-2.5-pro",
			AnalyticsModel:  "gemini-2.5-pro",
			Provider:        "gemini",
			InputTokens:     100,
			OutputTokens:    60,
			ReasoningTokens: 40,
			TotalTokens:     200,
			Stream:          &streamTrue,
			TTFTMS:          &ttft500,
			LatencyMS:       &lat2500,
			CreatedAtMS:     bucketMS + 2000,
		},
		{
			EventHash:       cubeHash("gemini-reasoning-only"),
			TimestampMS:     bucketMS + 3000,
			Timestamp:       "2027-01-15T08:00:03Z",
			Model:           "gemini-2.5-pro",
			AnalyticsModel:  "gemini-2.5-pro",
			Provider:        "gemini",
			InputTokens:     100,
			OutputTokens:    0,
			ReasoningTokens: 80,
			TotalTokens:     180,
			Stream:          &streamTrue,
			TTFTMS:          &ttft500,
			LatencyMS:       &lat2500,
			CreatedAtMS:     bucketMS + 3000,
		},
		{
			EventHash:       cubeHash("openai-zero-out-reasoning"),
			TimestampMS:     bucketMS + 4000,
			Timestamp:       "2027-01-15T08:00:04Z",
			Model:           "gpt-5",
			AnalyticsModel:  "gpt-5",
			Provider:        "openai",
			InputTokens:     100,
			OutputTokens:    0,
			ReasoningTokens: 80,
			TotalTokens:     180,
			Stream:          &streamTrue,
			TTFTMS:          &ttft200,
			LatencyMS:       &lat1200,
			CreatedAtMS:     bucketMS + 4000,
		},
	}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	repo := New(db)
	if _, err := repo.CatchUp(ctx, 100, bucketMS+10_000); err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	res, err := repo.QueryRange(ctx, Filter{FromMS: bucketMS, ToMS: bucketMS + hourMS, IncludeFailed: true})
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	byModel := make(map[string]Row, len(res.Rows))
	for _, row := range res.Rows {
		byModel[row.AnalyticsModel] = row
	}
	longRow := byModel["gpt-5.4"]
	if longRow.LongInputTokens != 300_000 ||
		longRow.LongOutputTokens != 10_000 ||
		longRow.LongCachedTokens != 25_000 ||
		longRow.LongCacheReadTokens != 20_000 ||
		longRow.LongCacheCreationTokens != 5_000 {
		t.Fatalf("gpt-5.4 long-context columns = %+v", longRow)
	}
	gemRow := byModel["gemini-2.5-pro"]
	if gemRow.StreamOutputTokens != 60 || gemRow.StreamReasoningTokens != 120 || gemRow.StreamDecodeMSSum != 4000 {
		t.Fatalf("gemini-2.5-pro stream columns = (out=%d reasoning=%d decode=%d), want (60, 120, 4000)",
			gemRow.StreamOutputTokens, gemRow.StreamReasoningTokens, gemRow.StreamDecodeMSSum)
	}
	oaiRow := byModel["gpt-5"]
	if oaiRow.StreamOutputTokens != 0 || oaiRow.StreamReasoningTokens != 0 || oaiRow.StreamDecodeMSSum != 0 {
		t.Fatalf("gpt-5 zero-output stream columns = (out=%d reasoning=%d decode=%d), want (0, 0, 0)",
			oaiRow.StreamOutputTokens, oaiRow.StreamReasoningTokens, oaiRow.StreamDecodeMSSum)
	}
}
