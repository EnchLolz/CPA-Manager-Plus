package worker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	_ "modernc.org/sqlite"
)

type sourceEventFixture struct {
	ID                  int64
	EventHash           string
	TimestampMS         int64
	Provider            string
	ExecutorType        string
	Model               string
	AuthType            string
	AuthIndex           string
	Source              string
	AccountSnapshot     string
	AuthLabelSnapshot   string
	AuthFileSnapshot    string
	AuthProviderSnap    string
	InputTokens         int64
	OutputTokens        int64
	ReasoningTokens     int64
	CachedTokens        int64
	CacheTokens         int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	TotalTokens         int64
	ServiceTier         string
	RequestServiceTier  string
	ResponseServiceTier string
	CacheInputMode      string
	NormUncached        *int64
	NormTotalInput      *int64
	RespMetadataJSON    *string
	RawJSON             string
}

func createFrozenSourceDB(t *testing.T, dir string, name string, events []sourceEventFixture) (string, string) {
	t.Helper()
	sourcePath := filepath.Join(dir, name)
	db, err := sqliterepo.Open(sourcePath)
	if err != nil {
		t.Fatalf("open source sqlite: %v", err)
	}
	for _, ev := range events {
		tsStr := time.UnixMilli(ev.TimestampMS).UTC().Format(time.RFC3339Nano)
		if _, err := db.Exec(`insert into usage_events (
			id, request_id, event_hash, timestamp_ms, timestamp,
			provider, executor_type, model, auth_type, auth_index, source,
			account_snapshot, auth_label_snapshot, auth_file_snapshot, auth_provider_snapshot,
			service_tier, request_service_tier, response_service_tier,
			cache_input_mode, input_tokens, output_tokens, reasoning_tokens,
			cached_tokens, cache_tokens, cache_read_tokens, cache_creation_tokens,
			normalized_uncached_input_tokens, normalized_total_input_tokens,
			total_tokens, response_metadata_json, raw_json, created_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ev.ID,
			fmt.Sprintf("req-%d", ev.ID),
			ev.EventHash,
			ev.TimestampMS,
			tsStr,
			nullableText(ev.Provider),
			nullableText(ev.ExecutorType),
			ev.Model,
			nullableText(ev.AuthType),
			nullableText(ev.AuthIndex),
			nullableText(ev.Source),
			nullableText(ev.AccountSnapshot),
			nullableText(ev.AuthLabelSnapshot),
			nullableText(ev.AuthFileSnapshot),
			nullableText(ev.AuthProviderSnap),
			nullableText(ev.ServiceTier),
			nullableText(ev.RequestServiceTier),
			nullableText(ev.ResponseServiceTier),
			nullableText(ev.CacheInputMode),
			ev.InputTokens,
			ev.OutputTokens,
			ev.ReasoningTokens,
			ev.CachedTokens,
			ev.CacheTokens,
			ev.CacheReadTokens,
			ev.CacheCreationTokens,
			ev.NormUncached,
			ev.NormTotalInput,
			ev.TotalTokens,
			ev.RespMetadataJSON,
			nullableText(ev.RawJSON),
			ev.TimestampMS,
		); err != nil {
			_ = db.Close()
			t.Fatalf("insert source event %d: %v", ev.ID, err)
		}
	}
	if _, err := db.Exec(`pragma wal_checkpoint(truncate)`); err != nil {
		_ = db.Close()
		t.Fatalf("checkpoint source db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close source db: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(sourcePath + suffix)
	}
	return sourcePath, computeFileSHA256(t, sourcePath)
}

func computeFileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file %s for sha256: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func nullableText(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func initBackfillRow(t *testing.T, st *store.Store, rec model.UpgradeHistoricalBackfill) {
	t.Helper()
	tx, err := st.SQLDB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin backfill init tx: %v", err)
	}
	if err := upgradebackfill.InitTx(context.Background(), tx, rec); err != nil {
		_ = tx.Rollback()
		t.Fatalf("init backfill row: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit backfill init tx: %v", err)
	}
}

func TestUpgradeHistoricalBackfillWorkerNormalBootZeroOverhead(t *testing.T) {
	t.Run("no backfill row invokes OnCompleted immediately", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		var completed atomic.Int32
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
			InitialDelay: 25 * time.Second,
			OnCompleted: func() {
				completed.Add(1)
			},
		})
		start := time.Now()
		w.Start(context.Background())
		w.Wait()
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("normal boot Start took %v, expected immediate completion", elapsed)
		}
		if got := completed.Load(); got != 1 {
			t.Fatalf("OnCompleted calls = %d, want 1", got)
		}
	})

	t.Run("already completed backfill invokes OnCompleted immediately", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		now := int64(1_780_000_000_000)
		initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusCompleted,
			SourcePath:           "/tmp/unused/usage.sqlite",
			SourceDBSHA256:       strings.Repeat("a", 64),
			SourceFingerprint:    "fp-1",
			HotWindowMS:          7 * 86_400_000,
			HotCutoffTimestampMS: 1_779_408_000_000,
			SourceMinEventID:     1,
			SourceMaxEventID:     10,
			CursorSourceEventID:  10,
			TotalSourceEvents:    10,
			HotCopiedEvents:      4,
			BackfilledEvents:     6,
			UpdatedAtMS:          now,
			CompletedAtMS:        &now,
			VerifiedAtMS:         &now,
		})

		var completed atomic.Int32
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
			InitialDelay: 25 * time.Second,
			OnCompleted: func() {
				completed.Add(1)
			},
		})
		start := time.Now()
		w.Start(context.Background())
		w.Wait()
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("completed backfill Start took %v, expected immediate completion", elapsed)
		}
		if got := completed.Load(); got != 1 {
			t.Fatalf("OnCompleted calls = %d, want 1", got)
		}
	})
}

func TestUpgradeHistoricalBackfillWorkerAscendingResumeAndCoalescedWake(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	day2 := day1 + dayMS
	hotCutoff := day1 + 2*dayMS // strictly UTC midnight

	sourceEvents := make([]sourceEventFixture, 0, 12)
	for i := int64(1); i <= 12; i++ {
		ts := day1 + i*3_600_000
		if i > 5 && i <= 10 {
			ts = day2 + i*3_600_000
		} else if i > 10 {
			// Hot window events (>= hotCutoff) already copied during cutover
			ts = hotCutoff + (i-10)*3_600_000
		}
		sourceEvents = append(sourceEvents, sourceEventFixture{
			ID:           i,
			EventHash:    fmt.Sprintf("hash-%03d", i),
			TimestampMS:  ts,
			Provider:     "openai",
			ExecutorType: "OpenAIExecutor",
			Model:        "gpt-5",
			InputTokens:  100 * i,
			OutputTokens: 20 * i,
			CachedTokens: 10 * i,
			TotalTokens:  120 * i,
		})
	}

	sourceDir := filepath.Join(t.TempDir(), "legacy-source")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatalf("mkdir source: %v", err)
	}
	sourcePath, sourceSHA := createFrozenSourceDB(t, sourceDir, "usage.sqlite", sourceEvents)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// Pre-populate hot events (id 11, 12) in target DB as CopyIn would.
	for _, ev := range sourceEvents[10:] {
		if _, err := st.SQLDB().Exec(`insert into usage_event_identity_ledger (
			event_hash, raw_event_id, timestamp_ms, bucket_ms,
			aggregate_schema_version, aggregate_structure_revision,
			first_seen_at_ms, updated_at_ms
		) values (?, null, ?, ?, 0, '', ?, ?)`,
			ev.EventHash, ev.TimestampMS, ev.TimestampMS-(ev.TimestampMS%3_600_000), ev.TimestampMS, ev.TimestampMS); err != nil {
			t.Fatalf("seed hot ledger: %v", err)
		}
		res, err := st.SQLDB().Exec(`insert into usage_events (
			event_hash, timestamp_ms, timestamp, provider, executor_type, model,
			input_tokens, output_tokens, cached_tokens, total_tokens, created_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ev.EventHash, ev.TimestampMS, "hot", ev.Provider, ev.ExecutorType, ev.Model,
			ev.InputTokens, ev.OutputTokens, ev.CachedTokens, ev.TotalTokens, ev.TimestampMS)
		if err != nil {
			t.Fatalf("seed hot event: %v", err)
		}
		rawID, _ := res.LastInsertId()
		if _, err := st.SQLDB().Exec(`update usage_event_identity_ledger set raw_event_id = ? where event_hash = ?`, rawID, ev.EventHash); err != nil {
			t.Fatalf("link hot ledger: %v", err)
		}
	}

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-ascending",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     12,
		CursorSourceEventID:  0,
		TotalSourceEvents:    12,
		HotCopiedEvents:      2,
		UpdatedAtMS:          hotCutoff,
	})

	// Run 1: crash/cancel mid-stream after 2 batches (4 cold rows copied).
	ctx1, cancel1 := context.WithCancel(context.Background())
	var wake1 atomic.Int32
	var completed1 atomic.Int32
	w1 := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:            2,
		BatchInterval:        time.Millisecond,
		InitialDelay:         -1,
		PauseRetryInterval:   20 * time.Millisecond,
		WakeEveryNBatches:    2, // wake right after batch 2
		WakeDebounceInterval: 30 * time.Second,
		MaxBatchesPerBurst:   2,
		ForbiddenTargetDir:   targetDir,
		WakeRollups: func() {
			wake1.Add(1)
			cancel1()
		},
		OnCompleted: func() {
			completed1.Add(1)
		},
	})
	w1.Start(ctx1)
	w1.Wait()

	if got := completed1.Load(); got != 0 {
		t.Fatalf("OnCompleted should not fire on cancelled mid-stream run, got %d", got)
	}
	midRec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
	if err != nil || !found {
		t.Fatalf("read mid-stream backfill state: found=%v err=%v", found, err)
	}
	if midRec.CursorSourceEventID != 4 || midRec.BackfilledEvents != 4 {
		t.Fatalf("mid-stream state = cursor:%d backfilled:%d, want cursor=4 backfilled=4",
			midRec.CursorSourceEventID, midRec.BackfilledEvents)
	}

	// Run 2: resume from cursor=4 to completion with coalesced wakes.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel2)
	var wake2 atomic.Int32
	completedCh := make(chan struct{}, 1)
	w2 := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:            2, // remaining 6 cold rows = 3 batches + 1 empty read
		BatchInterval:        time.Millisecond,
		InitialDelay:         -1,
		PauseRetryInterval:   20 * time.Millisecond,
		WakeEveryNBatches:    10, // should NOT wake on every batch; wakes once at completion
		WakeDebounceInterval: 30 * time.Second,
		MaxBatchesPerBurst:   10,
		ForbiddenTargetDir:   targetDir,
		WakeRollups: func() {
			wake2.Add(1)
		},
		OnCompleted: func() {
			select {
			case completedCh <- struct{}{}:
			default:
			}
		},
	})
	w2.Start(ctx2)
	select {
	case <-completedCh:
	case <-ctx2.Done():
		t.Fatal("timed out waiting for resumed backfill completion")
	}
	w2.Wait()

	if got := wake2.Load(); got != 1 {
		t.Fatalf("coalesced WakeRollups calls across 3 batches + completion = %d, want 1", got)
	}

	finalRec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
	if err != nil || !found {
		t.Fatalf("read final backfill state: found=%v err=%v", found, err)
	}
	if finalRec.Status != model.UpgradeBackfillStatusCompleted ||
		finalRec.BackfilledEvents != 10 ||
		finalRec.SkippedDuplicateEvents != 0 ||
		finalRec.CompletedAtMS == nil ||
		finalRec.VerifiedAtMS == nil {
		t.Fatalf("unexpected final backfill record: %+v", finalRec)
	}

	var eventCount, ledgerLinked int64
	var sumInput, sumOutput, sumTotal int64
	if err := st.SQLDB().QueryRow(`select count(*), coalesce(sum(input_tokens),0), coalesce(sum(output_tokens),0), coalesce(sum(total_tokens),0) from usage_events`).
		Scan(&eventCount, &sumInput, &sumOutput, &sumTotal); err != nil {
		t.Fatalf("sum target usage_events: %v", err)
	}
	if err := st.SQLDB().QueryRow(`select count(*) from usage_event_identity_ledger where raw_event_id is not null`).
		Scan(&ledgerLinked); err != nil {
		t.Fatalf("count linked ledger rows: %v", err)
	}
	if eventCount != 12 || ledgerLinked != 12 {
		t.Fatalf("counts = events:%d ledger:%d, want 12/12", eventCount, ledgerLinked)
	}
	// Sum 1..12 = 78 -> input=7800, output=1560, total=9360
	if sumInput != 7800 || sumOutput != 1560 || sumTotal != 9360 {
		t.Fatalf("token sums = (%d, %d, %d), want (7800, 1560, 9360)", sumInput, sumOutput, sumTotal)
	}
}

func TestUpgradeHistoricalBackfillLegacyHashAndInlineNormalization(t *testing.T) {
	const dayMS = int64(86_400_000)
	coldTS := int64(1_770_000_000_000)/dayMS*dayMS + 3_600_000
	hotCutoff := coldTS - (coldTS % dayMS) + dayMS

	respMeta := ""
	events := []sourceEventFixture{
		{
			ID:                  1,
			EventHash:           "legacy-non-hex-devin-838",
			TimestampMS:         coldTS,
			Provider:            "devin",
			ExecutorType:        "DevinExecutor",
			Model:               "claude-fable-5-1",
			InputTokens:         229788,
			OutputTokens:        1775,
			CachedTokens:        228021,
			CacheReadTokens:     228021,
			CacheCreationTokens: 0,
			TotalTokens:         231563,
			CacheInputMode:      "separate_from_input",
			RawJSON:             `{"tokens":{"input_tokens":229788,"output_tokens":1775,"cached_tokens":228021,"cache_read_tokens":228021,"cache_creation_tokens":0,"total_tokens":231563}}`,
		},
		{
			ID:               2,
			EventHash:        "legacy-short:hdr-1",
			TimestampMS:      coldTS + 1000,
			Provider:         "anthropic",
			ExecutorType:     "ClaudeExecutor",
			Model:            "claude-sonnet-4",
			InputTokens:      100,
			OutputTokens:     20,
			CacheReadTokens:  30,
			TotalTokens:      150,
			RespMetadataJSON: &respMeta,
			RawJSON:          `{"response_headers":{"x-codex-primary-used-percent":"42","x-request-id":"req_hdr_123"}}`,
		},
		{
			ID:           3,
			EventHash:    "legacy-unsupported-hdr-only",
			TimestampMS:  coldTS + 2000,
			Provider:     "openai",
			ExecutorType: "OpenAIExecutor",
			Model:        "gpt-5",
			InputTokens:  50,
			OutputTokens: 10,
			TotalTokens:  60,
			RawJSON:      `{"response_headers":{"x-custom-unknown":"val"}}`,
		},
	}

	sourceDir := filepath.Join(t.TempDir(), "legacy-src")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatalf("mkdir source: %v", err)
	}
	sourcePath, sourceSHA := createFrozenSourceDB(t, sourceDir, "usage.sqlite", events)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-norm",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     3,
		CursorSourceEventID:  0,
		TotalSourceEvents:    3,
		UpdatedAtMS:          hotCutoff,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	doneCh := make(chan struct{}, 1)
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          2,
		BatchInterval:      time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		OnCompleted:        func() { doneCh <- struct{}{} },
	})
	w.Start(ctx)
	select {
	case <-doneCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for normalization backfill")
	}
	w.Wait()

	var mode string
	var uncached, totalInput int64
	if err := st.SQLDB().QueryRow(`select cache_input_mode, normalized_uncached_input_tokens, normalized_total_input_tokens
		from usage_events where event_hash = 'legacy-non-hex-devin-838'`).
		Scan(&mode, &uncached, &totalInput); err != nil {
		t.Fatalf("query devin-838 event: %v", err)
	}
	if mode != usage.CacheInputModeReadIncludedCreationSeparate || uncached != 1767 || totalInput != 229788 {
		t.Fatalf("devin-838 normalized = (%s, %d, %d), want (%s, 1767, 229788)",
			mode, uncached, totalInput, usage.CacheInputModeReadIncludedCreationSeparate)
	}

	var ledgerHash string
	if err := st.SQLDB().QueryRow(`select event_hash from usage_event_identity_ledger where event_hash = 'legacy-non-hex-devin-838'`).
		Scan(&ledgerHash); err != nil || ledgerHash != "legacy-non-hex-devin-838" {
		t.Fatalf("ledger hash = %q err=%v, want verbatim legacy hash", ledgerHash, err)
	}

	var metaJSON, traceID string
	var usedPct float64
	if err := st.SQLDB().QueryRow(`select coalesce(response_metadata_json,''), coalesce(header_quota_used_percent,0), coalesce(header_trace_id,'')
		from usage_events where event_hash = 'legacy-short:hdr-1'`).
		Scan(&metaJSON, &usedPct, &traceID); err != nil {
		t.Fatalf("query header metadata event: %v", err)
	}
	if metaJSON == "" || metaJSON == "{}" || usedPct != 42 || traceID != "req_hdr_123" {
		t.Fatalf("derived header metadata = json:%q usedPct:%v traceID:%q", metaJSON, usedPct, traceID)
	}

	var unsupportedMeta string
	if err := st.SQLDB().QueryRow(`select coalesce(response_metadata_json,'') from usage_events where event_hash = 'legacy-unsupported-hdr-only'`).
		Scan(&unsupportedMeta); err != nil {
		t.Fatalf("query unsupported header event: %v", err)
	}
	if unsupportedMeta != "{}" {
		t.Fatalf("unsupported header response_metadata_json = %q, want {}", unsupportedMeta)
	}
}

func TestUpgradeHistoricalBackfillConcurrentLiveInsertAndRollupOrdering(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + 2*dayMS

	coldTS := day1 + 3_600_000
	liveTSNewer := day1 + dayMS + 7_200_000 // newer than coldTS, still < hotCutoff to test live cold overlap too!
	liveTSNewest := hotCutoff + 3_600_000

	coldEvents := make([]sourceEventFixture, 0, 20)
	for i := int64(1); i <= 20; i++ {
		coldEvents = append(coldEvents, sourceEventFixture{
			ID:                i,
			EventHash:         sha256StringHex(fmt.Sprintf("cold-overlap-%03d", i)),
			TimestampMS:       coldTS + i*1000,
			Provider:          "anthropic",
			ExecutorType:      "ClaudeExecutor",
			Model:             "claude-sonnet-4",
			AuthType:          "oauth",
			AuthIndex:         "auth-acct-1",
			Source:            "acct-1@example.com",
			AccountSnapshot:   "acct-1@example.com",
			AuthLabelSnapshot: "Acct 1",
			AuthFileSnapshot:  "acct-1.json",
			AuthProviderSnap:  "anthropic",
			InputTokens:       100,
			OutputTokens:      50,
			TotalTokens:       150,
			RawJSON:           fmt.Sprintf(`{"response_headers":{"x-request-id":"cold-trace-%d"}}`, i),
		})
	}

	sourceDir := filepath.Join(t.TempDir(), "legacy-src")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatalf("mkdir source: %v", err)
	}
	sourcePath, sourceSHA := createFrozenSourceDB(t, sourceDir, "usage.sqlite", coldEvents)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eventRepo := usageevent.New(st.SQLDB())
	// Pre-insert a newer live event for the same account BEFORE cold rows are backfilled.
	if inserted, err := eventRepo.InsertBatch(context.Background(), []usage.Event{
		{
			EventHash:            sha256StringHex("live-newest-header-event"),
			TimestampMS:          liveTSNewest,
			Timestamp:            time.UnixMilli(liveTSNewest).UTC().Format(time.RFC3339Nano),
			Provider:             "anthropic",
			ExecutorType:         "ClaudeExecutor",
			Model:                "claude-sonnet-4",
			AuthType:             "oauth",
			AuthIndex:            "auth-acct-1",
			Source:               "acct-1@example.com",
			AccountSnapshot:      "acct-1@example.com",
			AuthFileSnapshot:     "acct-1.json",
			AuthProviderSnapshot: "anthropic",
			InputTokens:          200,
			OutputTokens:         40,
			TotalTokens:          240,
			RawJSON:              `{"response_headers":{"x-request-id":"live-latest-trace","x-codex-primary-used-percent":"88"}}`,
			HeaderTraceID:        "live-latest-trace",
		},
	}); err != nil || inserted.Inserted != 1 {
		t.Fatalf("seed live newest event: inserted=%+v err=%v", inserted, err)
	}

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-live-overlap",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     20,
		CursorSourceEventID:  0,
		TotalSourceEvents:    20,
		UpdatedAtMS:          hotCutoff,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)

	accountWorker := NewAccountHistoryRollupWorker(st)
	accountWorker.SetInitialDelay(0)
	pricingWorker := NewUsagePricingRollupWorker(st)
	pricingWorker.SetInitialDelay(0)
	accountWorker.Start(ctx)
	pricingWorker.Start(ctx)

	// Concurrently write live events (including one colliding hash and one cold-window live event)
	// while backfill runs!
	var liveErr error
	var liveWG sync.WaitGroup
	liveWG.Add(1)
	go func() {
		defer liveWG.Done()
		for step := int64(0); step < 5; step++ {
			batch := []usage.Event{
				{
					EventHash:            sha256StringHex(fmt.Sprintf("live-concurrent-%d", step)),
					TimestampMS:          liveTSNewer + step*1000,
					Timestamp:            time.UnixMilli(liveTSNewer + step*1000).UTC().Format(time.RFC3339Nano),
					Provider:             "anthropic",
					ExecutorType:         "ClaudeExecutor",
					Model:                "claude-sonnet-4",
					AuthType:             "oauth",
					AuthIndex:            "auth-acct-1",
					Source:               "acct-1@example.com",
					AccountSnapshot:      "acct-1@example.com",
					AuthFileSnapshot:     "acct-1.json",
					AuthProviderSnapshot: "anthropic",
					InputTokens:          10,
					OutputTokens:         5,
					TotalTokens:          15,
				},
			}
			if step == 2 {
				// Colliding event_hash with cold event 10
				batch = append(batch, usage.Event{
					EventHash:            sha256StringHex("cold-overlap-010"),
					TimestampMS:          coldTS + 10*1000,
					Timestamp:            time.UnixMilli(coldTS + 10*1000).UTC().Format(time.RFC3339Nano),
					Provider:             "anthropic",
					ExecutorType:         "ClaudeExecutor",
					Model:                "claude-sonnet-4",
					AuthType:             "oauth",
					AuthIndex:            "auth-acct-1",
					Source:               "acct-1@example.com",
					AccountSnapshot:      "acct-1@example.com",
					AuthFileSnapshot:     "acct-1.json",
					AuthProviderSnapshot: "anthropic",
					InputTokens:          100,
					OutputTokens:         50,
					TotalTokens:          150,
				})
			}
			if _, err := eventRepo.InsertBatch(ctx, batch); err != nil {
				liveErr = err
				return
			}
			accountWorker.Wake()
			pricingWorker.Wake()
			time.Sleep(2 * time.Millisecond)
		}
	}()

	completedCh := make(chan struct{}, 1)
	backfillWorker := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          3,
		BatchInterval:      2 * time.Millisecond,
		InitialDelay:       -1,
		WakeEveryNBatches:  3,
		ForbiddenTargetDir: targetDir,
		WakeRollups: func() {
			accountWorker.Wake()
			pricingWorker.Wake()
		},
		OnCompleted: func() {
			select {
			case completedCh <- struct{}{}:
			default:
			}
		},
	})
	backfillWorker.Start(ctx)
	liveWG.Wait()
	if liveErr != nil {
		t.Fatalf("concurrent live InsertBatch failed (possible SQLITE_BUSY): %v", liveErr)
	}

	select {
	case <-completedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for concurrent backfill completion")
	}
	backfillWorker.Wait()

	// Wait until rollup workers catch up to the final usage_events max id.
	var maxEventID int64
	if err := st.SQLDB().QueryRow(`select coalesce(max(id), 0) from usage_events`).Scan(&maxEventID); err != nil {
		t.Fatalf("read max usage_events id: %v", err)
	}
	// A worker that meets a locked database waits out SQLite's 5s busy timeout and
	// then retries, so a busy host needs room for more than one such wait.
	caughtUp := false
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); {
		var acctCP, metadataCP int64
		_ = st.SQLDB().QueryRow(`select coalesce(last_event_id, 0) from usage_rollup_checkpoints where name = 'account_history'`).Scan(&acctCP)
		_ = st.SQLDB().QueryRow(`select coalesce(coverage_event_id, 0) from usage_monitoring_rollup_state where rollup_name = 'metadata_v1'`).Scan(&metadataCP)
		if acctCP >= maxEventID && metadataCP >= maxEventID {
			caughtUp = true
			break
		}
		accountWorker.Wake()
		pricingWorker.Wake()
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	accountWorker.Wait()
	pricingWorker.Wait()
	if !caughtUp {
		t.Fatalf("rollup workers did not catch up to event %d", maxEventID)
	}

	var totalEvents int64
	if err := st.SQLDB().QueryRow(`select count(*) from usage_events`).Scan(&totalEvents); err != nil {
		t.Fatalf("count usage_events: %v", err)
	}
	// 20 cold + 1 live newest + 5 live concurrent (cold-overlap-010 deduplicated) = 26
	if totalEvents != 26 {
		t.Fatalf("total usage_events = %d, want 26 (no duplicates)", totalEvents)
	}

	// Verify usage_monitoring_header_latest_v1 was NOT overwritten by older cold timestamps.
	var latestTS int64
	var latestTrace string
	if err := st.SQLDB().QueryRow(`select timestamp_ms, coalesce(header_trace_id, '') from usage_monitoring_header_latest_v1 limit 1`).
		Scan(&latestTS, &latestTrace); err != nil {
		t.Fatalf("query usage_monitoring_header_latest_v1: %v", err)
	}
	if latestTS != liveTSNewest || latestTrace != "live-latest-trace" {
		t.Fatalf("header_latest = (ts=%d trace=%q), want (ts=%d trace=live-latest-trace)",
			latestTS, latestTrace, liveTSNewest)
	}

	// Verify usage_account_model_rollups first_seen_ms & last_seen_ms exact.
	var firstSeen, lastSeen, calls int64
	if err := st.SQLDB().QueryRow(`select min(first_seen_ms), max(last_seen_ms), coalesce(sum(calls), 0) from usage_account_model_rollups`).
		Scan(&firstSeen, &lastSeen, &calls); err != nil {
		t.Fatalf("query usage_account_model_rollups: %v", err)
	}
	wantFirstSeen := coldTS + 1000
	if firstSeen != wantFirstSeen || lastSeen != liveTSNewest || calls != 26 {
		t.Fatalf("account rollups = (first=%d last=%d calls=%d), want (%d, %d, 26)",
			firstSeen, lastSeen, calls, wantFirstSeen, liveTSNewest)
	}
}

func sha256StringHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestUpgradeHistoricalBackfillSourceSecurityAndDriftFailClosed(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + dayMS

	baseEvents := []sourceEventFixture{
		{
			ID:          1,
			EventHash:   "sec-event-1",
			TimestampMS: day1 + 1000,
			Provider:    "openai",
			Model:       "gpt-5",
			InputTokens: 10,
			TotalTokens: 10,
		},
	}

	runPausedCase := func(t *testing.T, setup func(t *testing.T, targetDir string) (sourcePath, sha string)) {
		t.Helper()
		targetDir := filepath.Join(t.TempDir(), "v2-data")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
		if err != nil {
			t.Fatalf("open target store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		sourcePath, sha := setup(t, targetDir)
		initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusPending,
			SourcePath:           sourcePath,
			SourceDBSHA256:       sha,
			SourceFingerprint:    "fp-sec",
			HotWindowMS:          dayMS,
			HotCutoffTimestampMS: hotCutoff,
			SourceMinEventID:     1,
			SourceMaxEventID:     1,
			CursorSourceEventID:  0,
			TotalSourceEvents:    1,
			UpdatedAtMS:          hotCutoff,
		})

		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		var completed atomic.Int32
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
			BatchSize:          10,
			BatchInterval:      time.Millisecond,
			InitialDelay:       -1,
			PauseRetryInterval: 5 * time.Second,
			ForbiddenTargetDir: targetDir,
			OnCompleted:        func() { completed.Add(1) },
		})
		w.Start(ctx)

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
			if err == nil && found && rec.Status == model.UpgradeBackfillStatusPaused && rec.FailedAttempts >= 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		w.Wait()

		rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if err != nil || !found {
			t.Fatalf("read paused record: found=%v err=%v", found, err)
		}
		if rec.Status != model.UpgradeBackfillStatusPaused || rec.FailedAttempts < 1 || rec.LastError == "" {
			t.Fatalf("expected paused state with failed_attempts>=1 and last_error, got %+v", rec)
		}
		if got := completed.Load(); got != 0 {
			t.Fatalf("OnCompleted should not fire on paused case, got %d", got)
		}
	}

	t.Run("missing source fails closed to paused", func(t *testing.T) {
		runPausedCase(t, func(t *testing.T, _ string) (string, string) {
			return filepath.Join(t.TempDir(), "missing.sqlite"), strings.Repeat("a", 64)
		})
	})

	t.Run("digest mismatch fails closed to paused", func(t *testing.T) {
		runPausedCase(t, func(t *testing.T, _ string) (string, string) {
			srcDir := filepath.Join(t.TempDir(), "src")
			_ = os.MkdirAll(srcDir, 0o755)
			path, _ := createFrozenSourceDB(t, srcDir, "usage.sqlite", baseEvents)
			return path, strings.Repeat("0", 64)
		})
	})

	t.Run("non-empty wal sidecar fails closed to paused", func(t *testing.T) {
		runPausedCase(t, func(t *testing.T, _ string) (string, string) {
			srcDir := filepath.Join(t.TempDir(), "src")
			_ = os.MkdirAll(srcDir, 0o755)
			path, sha := createFrozenSourceDB(t, srcDir, "usage.sqlite", baseEvents)
			if err := os.WriteFile(path+"-wal", []byte("non-empty-wal-frame"), 0o600); err != nil {
				t.Fatalf("write wal sidecar: %v", err)
			}
			return path, sha
		})
	})

	t.Run("symlink source fails closed to paused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require elevated privileges on Windows")
		}
		runPausedCase(t, func(t *testing.T, _ string) (string, string) {
			srcDir := filepath.Join(t.TempDir(), "src")
			_ = os.MkdirAll(srcDir, 0o755)
			realPath, sha := createFrozenSourceDB(t, srcDir, "real.sqlite", baseEvents)
			linkPath := filepath.Join(srcDir, "link.sqlite")
			if err := os.Symlink(realPath, linkPath); err != nil {
				t.Fatalf("create symlink: %v", err)
			}
			return linkPath, sha
		})
	})

	t.Run("source path inside forbidden target dir fails closed to paused", func(t *testing.T) {
		runPausedCase(t, func(t *testing.T, targetDir string) (string, string) {
			nested := filepath.Join(targetDir, "nested-backup")
			_ = os.MkdirAll(nested, 0o755)
			path, sha := createFrozenSourceDB(t, nested, "usage.sqlite", baseEvents)
			return path, sha
		})
	})
	t.Run("symlinked parent dir into forbidden target dir fails closed to paused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require elevated privileges on Windows")
		}
		runPausedCase(t, func(t *testing.T, targetDir string) (string, string) {
			nested := filepath.Join(targetDir, "nested-real")
			_ = os.MkdirAll(nested, 0o755)
			realPath, sha := createFrozenSourceDB(t, nested, "usage.sqlite", baseEvents)
			_ = realPath
			symlinkDir := filepath.Join(t.TempDir(), "via-parent-symlink")
			if err := os.Symlink(nested, symlinkDir); err != nil {
				t.Fatalf("create parent dir symlink: %v", err)
			}
			return filepath.Join(symlinkDir, "usage.sqlite"), sha
		})
	})

	t.Run("non-empty wal sidecar mid-read returns ErrBackfillSourceSidecarPresent", func(t *testing.T) {
		srcDir := filepath.Join(t.TempDir(), "src")
		_ = os.MkdirAll(srcDir, 0o755)
		path, sha := createFrozenSourceDB(t, srcDir, "usage.sqlite", baseEvents)
		src := NewLocalReadOnlyBackfillSource(path, t.TempDir())
		if err := src.Open(context.Background(), sha); err != nil {
			t.Fatalf("open source: %v", err)
		}
		t.Cleanup(func() { _ = src.Close() })

		// Simulate mid-flight WAL appearing while reader is open.
		if err := os.WriteFile(path+"-wal", []byte("dirty"), 0o600); err != nil {
			t.Fatalf("write dirty wal: %v", err)
		}
		_, err := src.ReadBatch(context.Background(), 0, 1, hotCutoff, 10)
		if !errors.Is(err, ErrBackfillSourceSidecarPresent) {
			t.Fatalf("ReadBatch error = %v, want ErrBackfillSourceSidecarPresent", err)
		}
		if errors.Is(err, ErrBackfillSourceChanged) {
			t.Fatalf("ReadBatch sidecar error must not unwrap as ErrBackfillSourceChanged: %v", err)
		}
	})

	t.Run("source modification mid-read returns ErrBackfillSourceChanged", func(t *testing.T) {
		srcDir := filepath.Join(t.TempDir(), "src")
		_ = os.MkdirAll(srcDir, 0o755)
		path, sha := createFrozenSourceDB(t, srcDir, "usage.sqlite", baseEvents)
		src := NewLocalReadOnlyBackfillSource(path, t.TempDir())
		if err := src.Open(context.Background(), sha); err != nil {
			t.Fatalf("open source: %v", err)
		}
		t.Cleanup(func() { _ = src.Close() })

		if err := os.WriteFile(path, []byte("rewritten-source-file"), 0o600); err != nil {
			t.Fatalf("rewrite source: %v", err)
		}
		if _, err := src.ReadBatch(context.Background(), 0, 1, hotCutoff, 10); !errors.Is(err, ErrBackfillSourceChanged) {
			t.Fatalf("ReadBatch error = %v, want ErrBackfillSourceChanged", err)
		}
	})

	t.Run("symlinked parent swapped into forbidden target dir mid-read fails closed", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require elevated privileges on Windows")
		}
		root := t.TempDir()
		realSrcDir := filepath.Join(root, "real-src")
		targetDir := filepath.Join(root, "v2-data")
		_ = os.MkdirAll(realSrcDir, 0o755)
		_ = os.MkdirAll(targetDir, 0o755)

		_, sha := createFrozenSourceDB(t, realSrcDir, "usage.sqlite", baseEvents)
		parentAlias := filepath.Join(root, "alias-parent")
		if err := os.Symlink(realSrcDir, parentAlias); err != nil {
			t.Fatalf("create initial parent symlink: %v", err)
		}
		aliasedSource := filepath.Join(parentAlias, "usage.sqlite")
		src := NewLocalReadOnlyBackfillSource(aliasedSource, targetDir)
		if err := src.Open(context.Background(), sha); err != nil {
			t.Fatalf("open aliased source: %v", err)
		}
		t.Cleanup(func() { _ = src.Close() })

		// Swap parent symlink mid-read to point inside forbidden targetDir.
		nestedTarget := filepath.Join(targetDir, "nested")
		_ = os.MkdirAll(nestedTarget, 0o755)
		_ = os.Remove(parentAlias)
		if err := os.Symlink(nestedTarget, parentAlias); err != nil {
			t.Fatalf("swap parent symlink: %v", err)
		}
		if _, err := src.ReadBatch(context.Background(), 0, 1, hotCutoff, 10); !errors.Is(err, ErrBackfillSourceUnavailable) {
			t.Fatalf("ReadBatch after parent symlink swap = %v, want ErrBackfillSourceUnavailable", err)
		}
	})

	t.Run("hardlinked source matching target usage.sqlite fails closed on open and recheck", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "src")
		targetDir := filepath.Join(root, "v2-data")
		_ = os.MkdirAll(srcDir, 0o755)
		_ = os.MkdirAll(targetDir, 0o755)

		targetDBPath := filepath.Join(targetDir, "usage.sqlite")
		targetDB, sha := createFrozenSourceDB(t, targetDir, "usage.sqlite", baseEvents)
		hardlinkSource := filepath.Join(srcDir, "linked.sqlite")
		if err := os.Link(targetDB, hardlinkSource); err != nil {
			t.Skipf("hardlinks unavailable on test filesystem: %v", err)
		}
		src := NewLocalReadOnlyBackfillSource(hardlinkSource, targetDir)
		if err := src.Open(context.Background(), sha); !errors.Is(err, ErrBackfillSourceUnavailable) {
			t.Fatalf("Open hardlinked target DB = %v, want ErrBackfillSourceUnavailable", err)
		}

		// Also verify mid-read replacement with a hardlink to targetDB is caught by recheckLocked.
		independentSource, independentSHA := createFrozenSourceDB(t, srcDir, "independent.sqlite", baseEvents)
		src2 := NewLocalReadOnlyBackfillSource(independentSource, targetDir)
		if err := src2.Open(context.Background(), independentSHA); err != nil {
			t.Fatalf("open independent source: %v", err)
		}
		t.Cleanup(func() { _ = src2.Close() })
		_ = os.Remove(independentSource)
		if err := os.Link(targetDBPath, independentSource); err != nil {
			t.Fatalf("replace source with hardlink to target DB: %v", err)
		}
		if _, err := src2.ReadBatch(context.Background(), 0, 1, hotCutoff, 10); !errors.Is(err, ErrBackfillSourceUnavailable) {
			t.Fatalf("ReadBatch after hardlink swap = %v, want ErrBackfillSourceUnavailable", err)
		}
	})
}

func TestUpgradeHistoricalBackfillVerificationMismatchMarksFailed(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + dayMS

	events := []sourceEventFixture{
		{
			ID:          1,
			EventHash:   "verify-fail-hash-1",
			TimestampMS: day1 + 1000,
			Provider:    "openai",
			Model:       "gpt-5",
			InputTokens: 100,
			TotalTokens: 100,
		},
	}
	srcDir := filepath.Join(t.TempDir(), "src")
	_ = os.MkdirAll(srcDir, 0o755)
	sourcePath, sourceSHA := createFrozenSourceDB(t, srcDir, "usage.sqlite", events)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	_ = os.MkdirAll(targetDir, 0o755)
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// Pretend cursor already passed ID 1 without actually copying row 1 to target!
	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusRunning,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-verify-fail",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     1,
		CursorSourceEventID:  1,
		TotalSourceEvents:    1,
		UpdatedAtMS:          hotCutoff,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	var completed atomic.Int32
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          10,
		BatchInterval:      time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		OnCompleted:        func() { completed.Add(1) },
	})
	w.Start(ctx)
	w.Wait()

	rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
	if err != nil || !found {
		t.Fatalf("read failed record: found=%v err=%v", found, err)
	}
	if rec.Status != model.UpgradeBackfillStatusFailed || rec.LastError == "" {
		t.Fatalf("expected failed status with diagnostic error, got %+v", rec)
	}
	if got := completed.Load(); got != 0 {
		t.Fatalf("OnCompleted must not fire on failed verification, got %d", got)
	}
}

func TestLocalReadOnlyBackfillSourceSupportsMinimalV114Schema(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + dayMS

	srcDir := filepath.Join(t.TempDir(), "minimal-src")
	_ = os.MkdirAll(srcDir, 0o755)
	sourcePath := filepath.Join(srcDir, "usage.sqlite")
	rawDB, err := sql.Open("sqlite", sourcePath)
	if err != nil {
		t.Fatalf("open minimal source: %v", err)
	}
	if _, err := rawDB.Exec(`create table usage_events (
		id integer primary key autoincrement,
		event_hash text not null unique,
		timestamp_ms integer not null,
		timestamp text not null,
		model text not null,
		input_tokens integer not null default 0,
		output_tokens integer not null default 0,
		total_tokens integer not null default 0
	);
	insert into usage_events (event_hash, timestamp_ms, timestamp, model, input_tokens, output_tokens, total_tokens)
	values ('minimal-v114-hash', ?, '2026-02-02T01:00:00Z', 'gpt-5', 10, 5, 15);`, day1+3_600_000); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed minimal source: %v", err)
	}
	_ = rawDB.Close()

	sha := computeFileSHA256(t, sourcePath)
	src := NewLocalReadOnlyBackfillSource(sourcePath, t.TempDir())
	if err := src.Open(context.Background(), sha); err != nil {
		t.Fatalf("open minimal source: %v", err)
	}
	defer func() { _ = src.Close() }()

	rows, err := src.ReadBatch(context.Background(), 0, 1, hotCutoff, 10)
	if err != nil {
		t.Fatalf("read minimal source batch: %v", err)
	}
	if len(rows) != 1 || rows[0].EventHash != "minimal-v114-hash" || rows[0].InputTokens != 10 {
		t.Fatalf("unexpected minimal rows: %+v", rows)
	}
	sums, err := src.ReadColdDaySummaries(context.Background(), 1, hotCutoff)
	if err != nil || len(sums) != 1 {
		t.Fatalf("read minimal day summaries: %+v err=%v", sums, err)
	}
}

func TestDerivedMaintenancePausesWhileHistoricalBackfillIsPending(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, err := st.SQLDB().Exec(`create table usage_account_model_rollups_legacy_v1120_rc2 (id integer primary key);
		insert into usage_account_model_rollups_legacy_v1120_rc2 (id) values (1);`); err != nil {
		t.Fatalf("seed legacy table: %v", err)
	}
	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           "/tmp/unused/usage.sqlite",
		SourceDBSHA256:       strings.Repeat("b", 64),
		SourceFingerprint:    "fp-pause-ddl",
		HotWindowMS:          86_400_000,
		HotCutoffTimestampMS: 1_770_000_000_000,
		SourceMinEventID:     1,
		SourceMaxEventID:     10,
		CursorSourceEventID:  0,
		TotalSourceEvents:    10,
		UpdatedAtMS:          1_770_000_000_000,
	})

	ctx, cancel := context.WithCancel(context.Background())
	waitFn := sqliterepo.StartDerivedMaintenanceTracked(ctx, st.SQLDB())
	time.Sleep(150 * time.Millisecond)
	cancel()
	waitFn()

	var count int
	if err := st.SQLDB().QueryRow(`select count(*) from sqlite_master where type = 'table' and name = 'usage_account_model_rollups_legacy_v1120_rc2'`).Scan(&count); err != nil {
		t.Fatalf("check legacy table: %v", err)
	}
	if count != 1 {
		t.Fatalf("legacy table count = %d, want 1 (derived maintenance must pause while backfill is pending)", count)
	}

	// Once backfill completes, derived maintenance immediately cleans up on start.
	now := int64(1_770_000_001_000)
	if err := upgradebackfill.New(st.SQLDB()).MarkCompleted(context.Background(), now, now); err != nil {
		t.Fatalf("mark backfill completed: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	waitFn2 := sqliterepo.StartDerivedMaintenanceTracked(ctx2, st.SQLDB())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := st.SQLDB().QueryRow(`select count(*) from sqlite_master where type = 'table' and name = 'usage_account_model_rollups_legacy_v1120_rc2'`).Scan(&count); err == nil && count == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel2()
	waitFn2()
	if count != 0 {
		t.Fatalf("legacy table still present after backfill completion (count=%d)", count)
	}
}

func TestUpgradeHistoricalBackfillFailedStatusOnStartupLeavesDownstreamGated(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusFailed,
		SourcePath:           "/tmp/unused/usage.sqlite",
		SourceDBSHA256:       strings.Repeat("c", 64),
		SourceFingerprint:    "fp-failed-boot",
		HotWindowMS:          86_400_000,
		HotCutoffTimestampMS: 1_770_000_000_000,
		SourceMinEventID:     1,
		SourceMaxEventID:     10,
		CursorSourceEventID:  5,
		TotalSourceEvents:    10,
		FailedAttempts:       1,
		LastError:            "cold summary mismatch",
		UpdatedAtMS:          1_770_000_000_000,
	})

	var completed atomic.Int32
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		InitialDelay: 25 * time.Second,
		OnCompleted:  func() { completed.Add(1) },
	})
	w.Start(context.Background())
	w.Wait()

	if got := completed.Load(); got != 0 {
		t.Fatalf("OnCompleted calls = %d, want 0 when backfill is failed", got)
	}
}

func TestUpgradeHistoricalBackfillYieldsToTrialHoldAndResumes(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + dayMS

	middleware.SetProcessTrialHoldGate(nil)
	middleware.ReleaseProcessTrialHold()
	t.Cleanup(func() {
		middleware.ReleaseProcessTrialHold()
		middleware.SetProcessTrialHoldGate(nil)
	})

	events := []sourceEventFixture{
		{
			ID:          1,
			EventHash:   "trial-hold-event-1",
			TimestampMS: day1 + 1000,
			Provider:    "openai",
			Model:       "gpt-5",
			InputTokens: 50,
			TotalTokens: 50,
		},
	}
	srcDir := filepath.Join(t.TempDir(), "src")
	_ = os.MkdirAll(srcDir, 0o755)
	sourcePath, sourceSHA := createFrozenSourceDB(t, srcDir, "usage.sqlite", events)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	_ = os.MkdirAll(targetDir, 0o755)
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-trial-hold",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     1,
		CursorSourceEventID:  0,
		TotalSourceEvents:    1,
		UpdatedAtMS:          hotCutoff,
	})

	middleware.EngageProcessTrialHold()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	completedCh := make(chan struct{}, 1)
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          10,
		BatchInterval:      5 * time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		OnCompleted:        func() { completedCh <- struct{}{} },
	})
	w.Start(ctx)

	time.Sleep(80 * time.Millisecond)
	var countWhileHeld int64
	if err := st.SQLDB().QueryRow(`select count(*) from usage_events`).Scan(&countWhileHeld); err != nil {
		t.Fatalf("count while held: %v", err)
	}
	if countWhileHeld != 0 {
		t.Fatalf("usage_events count while trial hold active = %d, want 0", countWhileHeld)
	}

	middleware.ReleaseProcessTrialHold()
	select {
	case <-completedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for backfill completion after trial hold release")
	}
	w.Wait()

	var countAfter int64
	if err := st.SQLDB().QueryRow(`select count(*) from usage_events`).Scan(&countAfter); err != nil {
		t.Fatalf("count after release: %v", err)
	}
	if countAfter != 1 {
		t.Fatalf("usage_events count after release = %d, want 1", countAfter)
	}
}

func TestUpgradeHistoricalBackfillCanonicalRev3NormalizationParity(t *testing.T) {
	const dayMS = int64(86_400_000)
	coldTS := int64(1_770_000_000_000)/dayMS*dayMS + 3_600_000
	hotCutoff := coldTS - (coldTS % dayMS) + dayMS

	partialMeta := `{"errors":{"kind":"rate_limit"}}`
	events := []sourceEventFixture{
		{
			ID:                  1,
			EventHash:           sha256StringHex("rev3-codex-fast-mode"),
			TimestampMS:         coldTS,
			Provider:            "codex",
			ExecutorType:        "CodexExecutor",
			Model:               "gpt-5.4",
			ServiceTier:         "default",
			RequestServiceTier:  "priority",
			ResponseServiceTier: "default",
			InputTokens:         100,
			OutputTokens:        25,
			TotalTokens:         125,
		},
		{
			ID:              2,
			EventHash:       sha256StringHex("rev3-empty-raw-persisted-mode"),
			TimestampMS:     coldTS + 1000,
			Provider:        "devin",
			ExecutorType:    "DevinExecutor",
			Model:           "claude-fable-5-1",
			CacheInputMode:  usage.CacheInputModeSeparate,
			InputTokens:     100,
			OutputTokens:    20,
			CachedTokens:    40,
			CacheReadTokens: 40,
			TotalTokens:     160,
			RawJSON:         "",
		},
		{
			ID:              3,
			EventHash:       sha256StringHex("rev3-explicit-raw-mode"),
			TimestampMS:     coldTS + 2000,
			Provider:        "devin",
			ExecutorType:    "DevinExecutor",
			Model:           "claude-fable-5-1",
			InputTokens:     100,
			OutputTokens:    20,
			CachedTokens:    40,
			CacheReadTokens: 40,
			TotalTokens:     160,
			RawJSON:         `{"cache_input_mode":"separate_from_input","tokens":{"input_tokens":100,"output_tokens":20,"cached_tokens":40,"cache_read_tokens":40,"total_tokens":160}}`,
		},
		{
			ID:               4,
			EventHash:        sha256StringHex("rev3-partial-response-metadata-merge"),
			TimestampMS:      coldTS + 3000,
			Provider:         "anthropic",
			ExecutorType:     "ClaudeExecutor",
			Model:            "claude-sonnet-4",
			InputTokens:      50,
			OutputTokens:     10,
			TotalTokens:      60,
			RespMetadataJSON: &partialMeta,
			RawJSON:          `{"response_headers":{"x-codex-primary-used-percent":"77","x-request-id":"req_merged_1"}}`,
		},
	}

	srcDir := filepath.Join(t.TempDir(), "src")
	_ = os.MkdirAll(srcDir, 0o755)
	sourcePath, sourceSHA := createFrozenSourceDB(t, srcDir, "usage.sqlite", events)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	_ = os.MkdirAll(targetDir, 0o755)
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-rev3-parity",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     4,
		CursorSourceEventID:  0,
		TotalSourceEvents:    4,
		UpdatedAtMS:          hotCutoff,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	doneCh := make(chan struct{}, 1)
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          4,
		BatchInterval:      time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		OnCompleted:        func() { doneCh <- struct{}{} },
	})
	w.Start(ctx)
	select {
	case <-doneCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for rev3 parity backfill")
	}
	w.Wait()

	var tier string
	if err := st.SQLDB().QueryRow(`select coalesce(service_tier, '') from usage_events where event_hash = ?`, events[0].EventHash).Scan(&tier); err != nil {
		t.Fatalf("query codex fast mode row: %v", err)
	}
	if tier != "priority" {
		t.Fatalf("codex fast mode service_tier = %q, want priority", tier)
	}

	for _, hash := range []string{events[1].EventHash, events[2].EventHash} {
		var mode string
		var uncached, totalInput int64
		if err := st.SQLDB().QueryRow(`select cache_input_mode, normalized_uncached_input_tokens, normalized_total_input_tokens from usage_events where event_hash = ?`, hash).
			Scan(&mode, &uncached, &totalInput); err != nil {
			t.Fatalf("query cache mode row %s: %v", hash, err)
		}
		if mode != usage.CacheInputModeSeparate || uncached != 100 || totalInput != 140 {
			t.Fatalf("row %s = (mode=%s uncached=%d total=%d), want (%s, 100, 140)",
				hash, mode, uncached, totalInput, usage.CacheInputModeSeparate)
		}
	}

	var metaJSON, errKind, traceID string
	var usedPct float64
	if err := st.SQLDB().QueryRow(`select coalesce(response_metadata_json, ''), coalesce(header_error_kind, ''), coalesce(header_quota_used_percent, 0), coalesce(header_trace_id, '')
		from usage_events where event_hash = ?`, events[3].EventHash).
		Scan(&metaJSON, &errKind, &usedPct, &traceID); err != nil {
		t.Fatalf("query merged metadata row: %v", err)
	}
	if errKind != "rate_limit" || usedPct != 77 || traceID != "req_merged_1" ||
		!strings.Contains(metaJSON, `"rate_limit"`) || !strings.Contains(metaJSON, `"req_merged_1"`) {
		t.Fatalf("merged response metadata = (json=%s errKind=%q usedPct=%v traceID=%q)",
			metaJSON, errKind, usedPct, traceID)
	}
}

func TestUpgradeHistoricalBackfillCorrectsDerivedTotalParity(t *testing.T) {
	const dayMS = int64(86_400_000)
	coldTS := int64(1_770_000_000_000)/dayMS*dayMS + 3_600_000
	hotCutoff := coldTS - (coldTS % dayMS) + dayMS
	oldSepInput := int64(120)

	events := []sourceEventFixture{
		{
			ID:              1,
			EventHash:       sha256StringHex("ta2-cold-claude-legacy-130"),
			TimestampMS:     coldTS,
			Provider:        "anthropic",
			Model:           "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     130,
			RawJSON:         `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20}}`,
		},
		{
			ID:              2,
			EventHash:       sha256StringHex("ta2-cold-gemini-alias-160"),
			TimestampMS:     coldTS + 1000,
			AuthType:        "aistudio",
			Model:           "custom-alias",
			CacheInputMode:  usage.CacheInputModeSeparate,
			InputTokens:     100,
			OutputTokens:    30,
			ReasoningTokens: 10,
			CachedTokens:    20,
			NormTotalInput:  &oldSepInput,
			TotalTokens:     160,
			RawJSON:         `{"model":"custom-alias","auth_type":"aistudio","tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}}`,
		},
		{
			ID:              3,
			EventHash:       sha256StringHex("ta2-cold-explicit-155"),
			TimestampMS:     coldTS + 2000,
			Provider:        "anthropic",
			Model:           "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     155,
			RawJSON:         `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":155}}`,
		},
	}

	srcDir := filepath.Join(t.TempDir(), "src")
	_ = os.MkdirAll(srcDir, 0o755)
	sourcePath, sourceSHA := createFrozenSourceDB(t, srcDir, "usage.sqlite", events)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	_ = os.MkdirAll(targetDir, 0o755)
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-ta2-derived-total",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     3,
		CursorSourceEventID:  0,
		TotalSourceEvents:    3,
		UpdatedAtMS:          hotCutoff,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	doneCh := make(chan struct{}, 1)
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          4,
		BatchInterval:      time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		OnCompleted:        func() { doneCh <- struct{}{} },
	})
	w.Start(ctx)
	select {
	case <-doneCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for derived total parity backfill")
	}
	w.Wait()

	wantTotals := map[string]int64{
		events[0].EventHash: 140,
		events[1].EventHash: 140,
		events[2].EventHash: 155,
	}
	for hash, wantTotal := range wantTotals {
		var gotTotal, gotInput int64
		if err := st.SQLDB().QueryRow(`select normalized_total_input_tokens, total_tokens from usage_events where event_hash = ?`, hash).
			Scan(&gotInput, &gotTotal); err != nil {
			t.Fatalf("query backfilled row %s: %v", hash, err)
		}
		if gotInput != 100 || gotTotal != wantTotal {
			t.Fatalf("backfilled row %s = (I=%d T=%d), want (100, %d)", hash, gotInput, gotTotal, wantTotal)
		}
	}

	// Verify normalized source day summary equals 435 (140+140+155, net decrease from raw 445)
	// and that a missing-token target day (434 < 435) still fails compareColdDaySummaries.
	src := NewLocalReadOnlyBackfillSource(sourcePath, targetDir)
	if err := src.Open(ctx, sourceSHA); err != nil {
		t.Fatalf("open source for summary check: %v", err)
	}
	t.Cleanup(func() { _ = src.Close() })
	srcSums, err := src.ReadColdDaySummaries(ctx, 3, hotCutoff)
	if err != nil {
		t.Fatalf("ReadColdDaySummaries: %v", err)
	}
	dayKey := time.Unix(coldTS/1000, 0).UTC().Format("2006-01-02")
	if srcSums[dayKey].TotalTokens != 435 {
		t.Fatalf("normalized source cold day total = %d, want 435", srcSums[dayKey].TotalTokens)
	}
	tamperedTarget := map[string]HistoricalColdDaySummary{
		dayKey: {
			Day:             dayKey,
			Count:           srcSums[dayKey].Count,
			InputTokens:     srcSums[dayKey].InputTokens,
			OutputTokens:    srcSums[dayKey].OutputTokens,
			ReasoningTokens: srcSums[dayKey].ReasoningTokens,
			TotalTokens:     434,
		},
	}
	if err := compareColdDaySummaries(srcSums, tamperedTarget); err == nil {
		t.Fatal("expected compareColdDaySummaries to reject tampered target total 434 < normalized source 435")
	}
}

type hookHistoricalBackfillSource struct {
	inner                  HistoricalBackfillSource
	onReadBatch            func(afterID, maxID, beforeTimestampMS int64, limit int) ([]HistoricalBackfillRow, error, bool)
	onVerifyFinalIntegrity func(ctx context.Context, expectedSHA256 string) error
	onReadColdDaySummaries func(ctx context.Context, maxID, beforeTimestampMS int64) (map[string]HistoricalColdDaySummary, error, bool)
	onReadColdHashBatch    func(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]historicalColdHashRow, error, bool)
}

func (h *hookHistoricalBackfillSource) Open(ctx context.Context, expectedSHA256 string) error {
	return h.inner.Open(ctx, expectedSHA256)
}

func (h *hookHistoricalBackfillSource) ReadBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]HistoricalBackfillRow, error) {
	if h.onReadBatch != nil {
		if rows, err, handled := h.onReadBatch(afterID, maxID, beforeTimestampMS, limit); handled {
			return rows, err
		}
	}
	return h.inner.ReadBatch(ctx, afterID, maxID, beforeTimestampMS, limit)
}

func (h *hookHistoricalBackfillSource) ReadColdDaySummaries(ctx context.Context, maxID, beforeTimestampMS int64) (map[string]HistoricalColdDaySummary, error) {
	if h.onReadColdDaySummaries != nil {
		if sums, err, handled := h.onReadColdDaySummaries(ctx, maxID, beforeTimestampMS); handled {
			return sums, err
		}
	}
	return h.inner.ReadColdDaySummaries(ctx, maxID, beforeTimestampMS)
}

func (h *hookHistoricalBackfillSource) VerifyFinalIntegrity(ctx context.Context, expectedSHA256 string) error {
	if h.onVerifyFinalIntegrity != nil {
		if err := h.onVerifyFinalIntegrity(ctx, expectedSHA256); err != nil {
			return err
		}
	}
	return h.inner.VerifyFinalIntegrity(ctx, expectedSHA256)
}

func (h *hookHistoricalBackfillSource) ReadColdHashBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]historicalColdHashRow, error) {
	if h.onReadColdHashBatch != nil {
		if rows, err, handled := h.onReadColdHashBatch(ctx, afterID, maxID, beforeTimestampMS, limit); handled {
			return rows, err
		}
	}
	if hr, ok := h.inner.(historicalColdHashReader); ok {
		return hr.ReadColdHashBatch(ctx, afterID, maxID, beforeTimestampMS, limit)
	}
	return nil, nil
}

func (h *hookHistoricalBackfillSource) Close() error {
	return h.inner.Close()
}

func newRetryDelayFixture(t *testing.T) (st *store.Store, target, path string) {
	t.Helper()
	const cutoff = int64(1_770_000_000_000)
	path, digest := createFrozenSourceDB(t, t.TempDir(), "usage.sqlite", []sourceEventFixture{
		{ID: 1, EventHash: sha256StringHex("retry-1"), TimestampMS: cutoff - 2, Provider: "openai", Model: "gpt-5", InputTokens: 1, TotalTokens: 1},
		{ID: 2, EventHash: sha256StringHex("retry-2"), TimestampMS: cutoff - 1, Provider: "openai", Model: "gpt-5", InputTokens: 2, TotalTokens: 2},
	})
	target = t.TempDir()
	var err error
	st, err = store.Open(filepath.Join(target, "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status: model.UpgradeBackfillStatusPending, SourcePath: path, SourceDBSHA256: digest,
		SourceFingerprint: digest, HotWindowMS: 86400000, HotCutoffTimestampMS: cutoff,
		SourceMinEventID: 1, SourceMaxEventID: 2, TotalSourceEvents: 2, UpdatedAtMS: cutoff,
	})
	return st, target, path
}

type retirementProbe struct {
	*hookHistoricalBackfillSource
	onRetire func()
}

func (p *retirementProbe) Retire(context.Context) error {
	p.onRetire()
	return nil
}

func TestUpgradeHistoricalBackfillVerificationRetryDelay(t *testing.T) {
	st, target, _ := newRetryDelayFixture(t)
	// Fail only the final write, after the cursor and all verification checks succeeded.
	if _, err := st.SQLDB().Exec(`create trigger reject_completion before update on upgrade_historical_backfill
		when old.status = 'verifying' and new.status = 'completed'
		begin select raise(abort, 'completion write rejected'); end`); err != nil {
		t.Fatal(err)
	}
	var pauses, retired, completed int
	const sidecarAttempt = 4 // zero-based, after saturating the delay
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		InitialDelay: -1, BatchInterval: -1, ForbiddenTargetDir: target,
		OnCompleted: func() { completed++ },
		SourceFactory: func(path string) HistoricalBackfillSource {
			return &retirementProbe{
				hookHistoricalBackfillSource: &hookHistoricalBackfillSource{
					inner: NewLocalReadOnlyBackfillSource(path, target),
					onVerifyFinalIntegrity: func(context.Context, string) error {
						if pauses == sidecarAttempt {
							return ErrBackfillSourceSidecarPresent
						}
						return nil
					},
				},
				onRetire: func() { retired++ },
			}
		},
	})
	wantMinutes := []int{1, 2, 3, 3, 1, 1, 2}
	w.run(context.Background(), func(ctx context.Context, delay time.Duration) bool {
		if pauses >= len(wantMinutes) || delay != time.Duration(wantMinutes[pauses])*time.Minute {
			t.Fatalf("verification pause %d: unexpected delay %v", pauses+1, delay)
		}
		wantError := "completion write rejected"
		if pauses == sidecarAttempt {
			wantError = ErrBackfillSourceSidecarPresent.Error()
		}
		rec, found, err := w.repo.Get(ctx)
		if err != nil || !found || rec.Status != model.UpgradeBackfillStatusPaused || !strings.Contains(rec.LastError, wantError) {
			t.Fatalf("pause %d: status=%s lastError=%q err=%v", pauses+1, rec.Status, rec.LastError, err)
		}
		if rec.CursorSourceEventID != 2 || rec.BackfilledEvents != 2 || rec.VerifiedAtMS != nil || rec.CompletedAtMS != nil || retired != 0 || completed != 0 {
			t.Fatalf("pause %d: cursor=%d backfilled=%d retired=%d completed=%d", pauses+1, rec.CursorSourceEventID, rec.BackfilledEvents, retired, completed)
		}
		pauses++
		if pauses == len(wantMinutes) {
			if _, err := st.SQLDB().Exec(`drop trigger reject_completion`); err != nil {
				t.Fatal(err)
			}
		}
		return true
	})
	rec, found, err := w.repo.Get(context.Background())
	if err != nil || !found || rec.Status != model.UpgradeBackfillStatusCompleted || rec.VerifiedAtMS == nil || rec.CompletedAtMS == nil || rec.SkippedDuplicateEvents != 0 || pauses != len(wantMinutes) || retired != 1 || completed != 1 {
		t.Fatalf("status=%s pauses=%d retired=%d completed=%d err=%v", rec.Status, pauses, retired, completed, err)
	}
}

func TestUpgradeHistoricalBackfillRetryDelayTracksCommittedProgress(t *testing.T) {
	st, target, path := newRetryDelayFixture(t)
	if err := os.Rename(path, path+".good"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := st.SQLDB().Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`create trigger pause_commit before insert on usage_events begin select raise(abort, 'pause commit'); end`)
	var pauses int
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		InitialDelay: -1, BatchInterval: -1, BatchSize: 1, ForbiddenTargetDir: target,
		SourceFactory: func(p string) HistoricalBackfillSource {
			return &hookHistoricalBackfillSource{
				inner: NewLocalReadOnlyBackfillSource(p, target),
				onReadBatch: func(_, _, _ int64, _ int) ([]HistoricalBackfillRow, error, bool) {
					switch pauses {
					case 4:
						return nil, fmt.Errorf("reader: %w", ErrBackfillSourceUnavailable), true
					case 7:
						return nil, fmt.Errorf("reader: %w", ErrBackfillSourceSidecarPresent), true
					case 10:
						return nil, errors.New("SQLITE_BUSY"), true
					}
					return nil, nil, false
				},
			}
		},
	})
	// Keep real source opens, SQLite commits and verification; replace only the wait.
	// Each transient read failure follows an elevated delay. The next failed
	// commit must start at one minute before increasing again.
	wantMinutes := []int{
		1, 2, 3, 3, // bad digest
		1, 1, 2, // unavailable, then two failed commits
		1, 1, 2, // sidecar, then two failed commits
		1, 1, 2, // busy, then two failed commits
		1, // first failure after advancing the cursor
	}
	w.run(context.Background(), func(ctx context.Context, delay time.Duration) bool {
		if pauses >= len(wantMinutes) || delay != time.Duration(wantMinutes[pauses])*time.Minute {
			t.Fatalf("pause %d: unexpected delay %v", pauses+1, delay)
		}
		pauses++
		rec, found, err := w.repo.Get(ctx)
		var cursor int64
		if pauses == len(wantMinutes) {
			cursor = 1
		}
		if err != nil || !found || rec.Status != model.UpgradeBackfillStatusPaused || rec.CursorSourceEventID != cursor || rec.VerifiedAtMS != nil {
			t.Fatalf("pause %d: status=%s cursor=%d err=%v", pauses, rec.Status, rec.CursorSourceEventID, err)
		}
		switch pauses {
		case 4:
			if err := os.Rename(path+".good", path); err != nil {
				t.Fatal(err)
			}
		case 8:
			if !strings.Contains(rec.LastError, ErrBackfillSourceSidecarPresent.Error()) {
				t.Fatalf("expected sidecar pause, got %q", rec.LastError)
			}
		case len(wantMinutes) - 1:
			exec(`drop trigger pause_commit`)
			exec(`create trigger pause_commit before insert on usage_events when new.total_tokens = 2 begin select raise(abort, 'pause commit'); end`)
		case len(wantMinutes):
			exec(`drop trigger pause_commit`)
		}
		return true
	})
	rec, found, err := w.repo.Get(context.Background())
	if err != nil || !found || pauses != len(wantMinutes) || rec.Status != model.UpgradeBackfillStatusCompleted || rec.BackfilledEvents != 2 || rec.SkippedDuplicateEvents != 0 || rec.VerifiedAtMS == nil {
		t.Fatalf("pauses=%d status=%s backfilled=%d skipped=%d err=%v", pauses, rec.Status, rec.BackfilledEvents, rec.SkippedDuplicateEvents, err)
	}
}

func TestUpgradeHistoricalBackfillVerifySidecarPauseAndRecovery(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + dayMS

	events := []sourceEventFixture{
		{
			ID:          1,
			EventHash:   sha256StringHex("sidecar-recover-1"),
			TimestampMS: day1 + 1000,
			Provider:    "openai",
			Model:       "gpt-5",
			InputTokens: 25,
			TotalTokens: 25,
		},
	}
	srcDir := filepath.Join(t.TempDir(), "src")
	_ = os.MkdirAll(srcDir, 0o755)
	sourcePath, sourceSHA := createFrozenSourceDB(t, srcDir, "usage.sqlite", events)

	targetDir := filepath.Join(t.TempDir(), "v2-data")
	_ = os.MkdirAll(targetDir, 0o755)
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open target store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           sourcePath,
		SourceDBSHA256:       sourceSHA,
		SourceFingerprint:    "fp-verify-sidecar-recover",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     1,
		CursorSourceEventID:  0,
		TotalSourceEvents:    1,
		UpdatedAtMS:          hotCutoff,
	})

	var injected atomic.Bool
	pausedSeenCh := make(chan struct{}, 1)
	completedCh := make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          10,
		BatchInterval:      2 * time.Millisecond,
		PauseRetryInterval: 20 * time.Millisecond,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
		SourceFactory: func(path string) HistoricalBackfillSource {
			inner := NewLocalReadOnlyBackfillSource(path, targetDir)
			return &hookHistoricalBackfillSource{
				inner: inner,
				onVerifyFinalIntegrity: func(context.Context, string) error {
					if injected.CompareAndSwap(false, true) {
						if err := os.WriteFile(path+"-wal", []byte("transient-wal-data"), 0o600); err != nil {
							return err
						}
						go func() {
							deadline := time.Now().Add(2 * time.Second)
							for time.Now().Before(deadline) {
								rec, found, getErr := upgradebackfill.New(st.SQLDB()).Get(context.Background())
								if getErr == nil && found && rec.Status == model.UpgradeBackfillStatusPaused && rec.FailedAttempts >= 1 {
									select {
									case pausedSeenCh <- struct{}{}:
									default:
									}
									_ = os.Remove(path + "-wal")
									return
								}
								time.Sleep(5 * time.Millisecond)
							}
						}()
					}
					return nil
				},
			}
		},
		OnCompleted: func() {
			select {
			case completedCh <- struct{}{}:
			default:
			}
		},
	})
	w.Start(ctx)

	select {
	case <-pausedSeenCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for paused state caused by pre-verify -wal sidecar")
	}
	select {
	case <-completedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for recovery completion after -wal removal")
	}
	w.Wait()

	rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
	if err != nil || !found || rec.Status != model.UpgradeBackfillStatusCompleted {
		t.Fatalf("final backfill state = (%+v, found=%v, err=%v), want completed", rec, found, err)
	}

	t.Run("ReadColdDaySummaries and ReadColdHashBatch distinguish sidecar pause from digest drift fail", func(t *testing.T) {
		srcDir2 := filepath.Join(t.TempDir(), "src2")
		_ = os.MkdirAll(srcDir2, 0o755)
		path2, sha2 := createFrozenSourceDB(t, srcDir2, "usage.sqlite", events)
		targetDir2 := filepath.Join(t.TempDir(), "v2-data2")
		_ = os.MkdirAll(targetDir2, 0o755)
		st2, err := store.Open(filepath.Join(targetDir2, "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store2: %v", err)
		}
		t.Cleanup(func() { _ = st2.Close() })

		initBackfillRow(t, st2, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusPending,
			SourcePath:           path2,
			SourceDBSHA256:       sha2,
			SourceFingerprint:    "fp-verify-phases-distinguish",
			HotWindowMS:          dayMS,
			HotCutoffTimestampMS: hotCutoff,
			SourceMinEventID:     1,
			SourceMaxEventID:     1,
			CursorSourceEventID:  0,
			TotalSourceEvents:    1,
			UpdatedAtMS:          hotCutoff,
		})

		var sidecarDayTriggered atomic.Bool
		var sidecarHashTriggered atomic.Bool
		pausedDayCh := make(chan struct{}, 1)
		pausedHashCh := make(chan struct{}, 1)
		completed2Ch := make(chan struct{}, 1)
		ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel2)

		w2 := NewUpgradeHistoricalBackfillWorker(st2, UpgradeHistoricalBackfillOptions{
			BatchSize:          10,
			BatchInterval:      2 * time.Millisecond,
			PauseRetryInterval: 20 * time.Millisecond,
			InitialDelay:       -1,
			ForbiddenTargetDir: targetDir2,
			SourceFactory: func(path string) HistoricalBackfillSource {
				return &hookHistoricalBackfillSource{
					inner: NewLocalReadOnlyBackfillSource(path, targetDir2),
					onReadColdDaySummaries: func(context.Context, int64, int64) (map[string]HistoricalColdDaySummary, error, bool) {
						if sidecarDayTriggered.CompareAndSwap(false, true) {
							select {
							case pausedDayCh <- struct{}{}:
							default:
							}
							return nil, fmt.Errorf("%w: source -wal sidecar is non-empty", ErrBackfillSourceSidecarPresent), true
						}
						return nil, nil, false
					},
					onReadColdHashBatch: func(context.Context, int64, int64, int64, int) ([]historicalColdHashRow, error, bool) {
						if sidecarHashTriggered.CompareAndSwap(false, true) {
							select {
							case pausedHashCh <- struct{}{}:
							default:
							}
							return nil, fmt.Errorf("%w: source unavailable temporarily", ErrBackfillSourceUnavailable), true
						}
						return nil, nil, false
					},
				}
			},
			OnCompleted: func() {
				select {
				case completed2Ch <- struct{}{}:
				default:
				}
			},
		})
		w2.Start(ctx2)
		select {
		case <-pausedDayCh:
		case <-ctx2.Done():
			t.Fatal("timed out waiting for ReadColdDaySummaries sidecar pause")
		}
		select {
		case <-pausedHashCh:
		case <-ctx2.Done():
			t.Fatal("timed out waiting for ReadColdHashBatch unavailable pause")
		}
		select {
		case <-completed2Ch:
		case <-ctx2.Done():
			t.Fatal("timed out waiting for completion after transient verification pauses")
		}
		w2.Wait()

		// Now confirm ErrBackfillSourceChanged in ReadColdDaySummaries fails terminally.
		st3, err := store.Open(filepath.Join(t.TempDir(), "target3.sqlite"))
		if err != nil {
			t.Fatalf("open store3: %v", err)
		}
		t.Cleanup(func() { _ = st3.Close() })
		initBackfillRow(t, st3, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusRunning,
			SourcePath:           path2,
			SourceDBSHA256:       sha2,
			SourceFingerprint:    "fp-verify-day-drift",
			HotWindowMS:          dayMS,
			HotCutoffTimestampMS: hotCutoff,
			SourceMinEventID:     1,
			SourceMaxEventID:     1,
			CursorSourceEventID:  1,
			TotalSourceEvents:    1,
			UpdatedAtMS:          hotCutoff,
		})
		w3 := NewUpgradeHistoricalBackfillWorker(st3, UpgradeHistoricalBackfillOptions{
			BatchSize:     10,
			BatchInterval: time.Millisecond,
			InitialDelay:  -1,
			SourceFactory: func(path string) HistoricalBackfillSource {
				return &hookHistoricalBackfillSource{
					inner: NewLocalReadOnlyBackfillSource(path, ""),
					onReadColdDaySummaries: func(context.Context, int64, int64) (map[string]HistoricalColdDaySummary, error, bool) {
						return nil, fmt.Errorf("%w: file modified post-backfill", ErrBackfillSourceChanged), true
					},
				}
			},
		})
		ctx3, cancel3 := context.WithTimeout(context.Background(), 5*time.Second)
		t.Cleanup(cancel3)
		w3.Start(ctx3)
		w3.Wait()
		rec3, found3, err3 := upgradebackfill.New(st3.SQLDB()).Get(context.Background())
		if err3 != nil || !found3 || rec3.Status != model.UpgradeBackfillStatusFailed {
			t.Fatalf("post-backfill digest drift in ReadColdDaySummaries = (%+v, found=%v, err=%v), want failed", rec3, found3, err3)
		}
	})

	t.Run("ErrBackfillSourceChanged during ReadColdHashBatch fails terminally", func(t *testing.T) {
		srcDir4 := filepath.Join(t.TempDir(), "src4")
		_ = os.MkdirAll(srcDir4, 0o755)
		path4, sha4 := createFrozenSourceDB(t, srcDir4, "usage.sqlite", events)
		st4, err := store.Open(filepath.Join(t.TempDir(), "target4.sqlite"))
		if err != nil {
			t.Fatalf("open store4: %v", err)
		}
		t.Cleanup(func() { _ = st4.Close() })
		initBackfillRow(t, st4, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusPending,
			SourcePath:           path4,
			SourceDBSHA256:       sha4,
			SourceFingerprint:    "fp-verify-hash-drift",
			HotWindowMS:          dayMS,
			HotCutoffTimestampMS: hotCutoff,
			SourceMinEventID:     1,
			SourceMaxEventID:     1,
			CursorSourceEventID:  0,
			TotalSourceEvents:    1,
			UpdatedAtMS:          hotCutoff,
		})
		w4 := NewUpgradeHistoricalBackfillWorker(st4, UpgradeHistoricalBackfillOptions{
			BatchSize:     10,
			BatchInterval: time.Millisecond,
			InitialDelay:  -1,
			SourceFactory: func(path string) HistoricalBackfillSource {
				return &hookHistoricalBackfillSource{
					inner: NewLocalReadOnlyBackfillSource(path, ""),
					onReadColdHashBatch: func(context.Context, int64, int64, int64, int) ([]historicalColdHashRow, error, bool) {
						return nil, fmt.Errorf("%w: file modified during hash verify", ErrBackfillSourceChanged), true
					},
				}
			},
		})
		ctx4, cancel4 := context.WithTimeout(context.Background(), 5*time.Second)
		t.Cleanup(cancel4)
		w4.Start(ctx4)
		w4.Wait()
		rec4, found4, err4 := upgradebackfill.New(st4.SQLDB()).Get(context.Background())
		if err4 != nil || !found4 || rec4.Status != model.UpgradeBackfillStatusFailed {
			t.Fatalf("post-backfill digest drift in ReadColdHashBatch = (%+v, found=%v, err=%v), want failed", rec4, found4, err4)
		}
	})
}

func TestUpgradeHistoricalBackfillVerifyFailureContextCancelAndMarkFailedError(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + dayMS

	t.Run("context cancel during verification failure leaves row verifying without marking failed", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		srcDir := filepath.Join(t.TempDir(), "src")
		_ = os.MkdirAll(srcDir, 0o755)
		sourcePath, sourceSHA := createFrozenSourceDB(t, srcDir, "usage.sqlite", nil)

		initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusRunning,
			SourcePath:           sourcePath,
			SourceDBSHA256:       sourceSHA,
			SourceFingerprint:    "fp-cancel-verify",
			HotWindowMS:          dayMS,
			HotCutoffTimestampMS: hotCutoff,
			TotalSourceEvents:    0,
			UpdatedAtMS:          hotCutoff,
		})

		ctx, cancel := context.WithCancel(context.Background())
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
			BatchSize:     10,
			BatchInterval: time.Millisecond,
			InitialDelay:  -1,
			SourceFactory: func(path string) HistoricalBackfillSource {
				return &hookHistoricalBackfillSource{
					inner: NewLocalReadOnlyBackfillSource(path, ""),
					onVerifyFinalIntegrity: func(context.Context, string) error {
						cancel()
						return ErrBackfillSourceChanged
					},
				}
			},
		})
		w.Start(ctx)
		w.Wait()

		rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if err != nil || !found {
			t.Fatalf("read backfill state: found=%v err=%v", found, err)
		}
		if rec.Status != model.UpgradeBackfillStatusVerifying {
			t.Fatalf("status after cancel during verification = %s, want verifying (must not poison failed)", rec.Status)
		}
	})

	t.Run("markFailed write failure pauses instead of abandoning verifying row", func(t *testing.T) {
		srcDir := filepath.Join(t.TempDir(), "src")
		_ = os.MkdirAll(srcDir, 0o755)
		events := []sourceEventFixture{{
			ID:          1,
			EventHash:   sha256StringHex("markfailed-retry-1"),
			TimestampMS: day1 + 1000,
			Provider:    "openai",
			Model:       "gpt-5",
			InputTokens: 10,
			TotalTokens: 10,
		}}
		sourcePath, sourceSHA := createFrozenSourceDB(t, srcDir, "usage.sqlite", events)

		targetDir := filepath.Join(t.TempDir(), "v2-data")
		_ = os.MkdirAll(targetDir, 0o755)
		st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		// Pretend cursor already passed ID 1 without copying row 1 so verification fails deterministically.
		initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusRunning,
			SourcePath:           sourcePath,
			SourceDBSHA256:       sourceSHA,
			SourceFingerprint:    "fp-markfailed-retry",
			HotWindowMS:          dayMS,
			HotCutoffTimestampMS: hotCutoff,
			SourceMinEventID:     1,
			SourceMaxEventID:     1,
			CursorSourceEventID:  1,
			TotalSourceEvents:    1,
			UpdatedAtMS:          hotCutoff,
		})

		// Block transitions to 'failed' so markFailed cannot persist initially.
		if _, err := st.SQLDB().Exec(`create trigger block_backfill_failed
			before update on upgrade_historical_backfill
			when new.status = 'failed'
			begin
				select raise(abort, 'simulated failed persistence outage');
			end`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
			BatchSize:          10,
			BatchInterval:      time.Millisecond,
			PauseRetryInterval: 20 * time.Millisecond,
			InitialDelay:       -1,
			ForbiddenTargetDir: targetDir,
		})
		w.Start(ctx)

		// Wait until worker fell back to paused (not stuck in verifying and not exited).
		deadline := time.Now().Add(3 * time.Second)
		pausedObserved := false
		for time.Now().Before(deadline) {
			rec, found, getErr := upgradebackfill.New(st.SQLDB()).Get(context.Background())
			if getErr == nil && found && rec.Status == model.UpgradeBackfillStatusPaused && rec.FailedAttempts >= 1 {
				pausedObserved = true
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !pausedObserved {
			t.Fatal("expected worker to transition verifying -> paused when markFailed failed")
		}

		// Allow failed transition again; worker must retry and persist terminal failed.
		if _, err := st.SQLDB().Exec(`drop trigger block_backfill_failed`); err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
		w.Wait()

		rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if err != nil || !found {
			t.Fatalf("read final backfill state: found=%v err=%v", found, err)
		}
		if rec.Status != model.UpgradeBackfillStatusFailed {
			t.Fatalf("final status = %s, want failed after trigger dropped", rec.Status)
		}
	})

	t.Run("when both markFailed and markPaused fail worker stays alive instead of abandoning verifying", func(t *testing.T) {
		srcDir := filepath.Join(t.TempDir(), "src")
		_ = os.MkdirAll(srcDir, 0o755)
		path, sha := createFrozenSourceDB(t, srcDir, "usage.sqlite", nil)
		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusRunning,
			SourcePath:           path,
			SourceDBSHA256:       sha,
			SourceFingerprint:    "fp-both-blocked",
			HotWindowMS:          dayMS,
			HotCutoffTimestampMS: hotCutoff,
			TotalSourceEvents:    0,
			UpdatedAtMS:          hotCutoff,
		})

		// Allow transition into verifying, then block all updates away from verifying temporarily.
		if _, err := st.SQLDB().Exec(`create trigger block_leave_verifying
			before update on upgrade_historical_backfill
			when old.status = 'verifying' and new.status in ('failed', 'paused')
			begin
				select raise(abort, 'simulated outage leaving verifying');
			end`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}

		var attempts atomic.Int32
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
			BatchSize:          10,
			BatchInterval:      time.Millisecond,
			PauseRetryInterval: 20 * time.Millisecond,
			InitialDelay:       -1,
			SourceFactory: func(p string) HistoricalBackfillSource {
				return &hookHistoricalBackfillSource{
					inner: NewLocalReadOnlyBackfillSource(p, ""),
					onVerifyFinalIntegrity: func(context.Context, string) error {
						attempts.Add(1)
						return ErrBackfillSourceChanged
					},
				}
			},
		})
		w.Start(ctx)

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if attempts.Load() >= 2 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if attempts.Load() < 2 {
			t.Fatalf("worker exited early while verifying transitions were blocked (attempts=%d)", attempts.Load())
		}

		if _, err := st.SQLDB().Exec(`drop trigger block_leave_verifying`); err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
		w.Wait()

		rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if err != nil || !found || rec.Status != model.UpgradeBackfillStatusFailed {
			t.Fatalf("final status after trigger dropped = (%+v, found=%v, err=%v), want failed", rec, found, err)
		}
	})
}

func TestUpgradeHistoricalBackfillGuardrails(t *testing.T) {
	t.Run("rejects empty or whitespace event_hash before touching ledger", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		rows := []HistoricalBackfillRow{{
			ID:          1,
			EventHash:   "   ",
			TimestampMS: 1_770_000_000_000,
			Timestamp:   "2026-02-02T00:00:00Z",
			Model:       "gpt-5",
		}}
		if _, err := prepareHistoricalBackfillRows(rows); err == nil {
			t.Fatal("prepareHistoricalBackfillRows accepted whitespace event_hash")
		}
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{InitialDelay: -1})
		if _, err := w.commitBackfillBatchTx(context.Background(), rows, 1); err == nil {
			t.Fatal("commitBackfillBatchTx accepted whitespace event_hash")
		}
		var ledgerCount, eventCount int64
		_ = st.SQLDB().QueryRow(`select count(*) from usage_event_identity_ledger`).Scan(&ledgerCount)
		_ = st.SQLDB().QueryRow(`select count(*) from usage_events`).Scan(&eventCount)
		if ledgerCount != 0 || eventCount != 0 {
			t.Fatalf("counts = ledger:%d events:%d, want 0/0", ledgerCount, eventCount)
		}
	})

	t.Run("rejects non-advancing cursor from custom source", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusPending,
			SourcePath:           "/unused/source/usage.sqlite",
			SourceDBSHA256:       strings.Repeat("d", 64),
			SourceFingerprint:    "fp-nonadvancing",
			HotWindowMS:          86_400_000,
			HotCutoffTimestampMS: 1_770_000_000_000,
			SourceMinEventID:     1,
			SourceMaxEventID:     10,
			CursorSourceEventID:  5,
			TotalSourceEvents:    10,
			UpdatedAtMS:          1_770_000_000_000,
		})

		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
			BatchSize:          5,
			BatchInterval:      time.Millisecond,
			PauseRetryInterval: 5 * time.Second,
			InitialDelay:       -1,
			SourceFactory: func(string) HistoricalBackfillSource {
				return &nonAdvancingStubSource{}
			},
		})
		w.Start(ctx)

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			rec, found, getErr := upgradebackfill.New(st.SQLDB()).Get(context.Background())
			if getErr == nil && found && rec.Status == model.UpgradeBackfillStatusPaused && rec.FailedAttempts >= 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		w.Wait()

		rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if err != nil || !found {
			t.Fatalf("read backfill state: found=%v err=%v", found, err)
		}
		if rec.Status != model.UpgradeBackfillStatusPaused || rec.CursorSourceEventID != 5 {
			t.Fatalf("unexpected record = %+v, want paused with cursor unchanged at 5", rec)
		}
	})

	t.Run("attachExistingLedgerStmt uses floor bucket division for negative timestamps", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
			Status:               model.UpgradeBackfillStatusRunning,
			SourcePath:           "/unused/source/usage.sqlite",
			SourceDBSHA256:       strings.Repeat("e", 64),
			SourceFingerprint:    "fp-neg-bucket",
			HotWindowMS:          86_400_000,
			HotCutoffTimestampMS: 1_770_000_000_000,
			SourceMinEventID:     1,
			SourceMaxEventID:     2,
			CursorSourceEventID:  0,
			TotalSourceEvents:    2,
			UpdatedAtMS:          1_770_000_000_000,
		})

		cases := []struct {
			id         int64
			hash       string
			tsMS       int64
			wantBucket int64
		}{
			{id: 1, hash: sha256StringHex("neg-ts-1"), tsMS: -1000, wantBucket: -3_600_000},
			{id: 2, hash: sha256StringHex("neg-ts-2"), tsMS: -3_600_001, wantBucket: -7_200_000},
		}
		for _, tc := range cases {
			if _, err := st.SQLDB().Exec(`insert into usage_events (
				event_hash, timestamp_ms, timestamp, model, input_tokens, output_tokens, total_tokens, created_at_ms
			) values (?, ?, '1969-12-31T23:59:59Z', 'gpt-5', 1, 1, 2, 100)`, tc.hash, tc.tsMS); err != nil {
				t.Fatalf("seed existing negative-ts event: %v", err)
			}
		}

		rows := []HistoricalBackfillRow{
			{ID: cases[0].id, EventHash: cases[0].hash, TimestampMS: cases[0].tsMS, Timestamp: "1969-12-31T23:59:59Z", Model: "gpt-5"},
			{ID: cases[1].id, EventHash: cases[1].hash, TimestampMS: cases[1].tsMS, Timestamp: "1969-12-31T22:59:59Z", Model: "gpt-5"},
		}
		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{InitialDelay: -1})
		if _, err := w.commitBackfillBatchTx(context.Background(), rows, 2); err != nil {
			t.Fatalf("commitBackfillBatchTx: %v", err)
		}
		for _, tc := range cases {
			var gotBucket int64
			if err := st.SQLDB().QueryRow(`select bucket_ms from usage_event_identity_ledger where event_hash = ?`, tc.hash).Scan(&gotBucket); err != nil {
				t.Fatalf("query bucket for %s: %v", tc.hash, err)
			}
			if gotBucket != tc.wantBucket {
				t.Fatalf("bucket_ms for ts=%d = %d, want %d", tc.tsMS, gotBucket, tc.wantBucket)
			}
		}
	})

	t.Run("runBackgroundWriteWithRetry releases mutation guard on panic", func(t *testing.T) {
		gate := middleware.NewTrialHoldGate(false, "")
		middleware.SetProcessTrialHoldGate(gate)
		t.Cleanup(func() {
			middleware.ReleaseProcessTrialHold()
			middleware.SetProcessTrialHoldGate(nil)
		})

		st, err := store.Open(filepath.Join(t.TempDir(), "target.sqlite"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{InitialDelay: -1})
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Fatal("expected panic from test callback")
				}
			}()
			_ = w.runBackgroundWriteWithRetry(context.Background(), func() error {
				panic("boom")
			})
		}()

		// If done() had leaked, WaitOtherInflightMutations would block until timeout.
		gate.Engage()
		waitCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := gate.WaitOtherInflightMutations(waitCtx); err != nil {
			t.Fatalf("background mutation guard leaked after panic: %v", err)
		}
	})
}

type nonAdvancingStubSource struct{}

func (s *nonAdvancingStubSource) Open(context.Context, string) error { return nil }
func (s *nonAdvancingStubSource) ReadBatch(context.Context, int64, int64, int64, int) ([]HistoricalBackfillRow, error) {
	return []HistoricalBackfillRow{{
		ID:          5,
		EventHash:   sha256StringHex("nonadvancing-row"),
		TimestampMS: 1_769_000_000_000,
		Timestamp:   "2026-01-20T00:00:00Z",
		Model:       "gpt-5",
	}}, nil
}
func (s *nonAdvancingStubSource) ReadColdDaySummaries(context.Context, int64, int64) (map[string]HistoricalColdDaySummary, error) {
	return map[string]HistoricalColdDaySummary{}, nil
}
func (s *nonAdvancingStubSource) VerifyFinalIntegrity(context.Context, string) error { return nil }
func (s *nonAdvancingStubSource) Close() error                                       { return nil }

func TestUpgradeHistoricalBackfillRedactsHostPathsFromLastError(t *testing.T) {
	const dayMS = int64(86_400_000)
	day1 := int64(1_770_000_000_000) / dayMS * dayMS
	hotCutoff := day1 + dayMS

	secretHostDir := filepath.Join(t.TempDir(), "secret-host-legacy-mount")
	_ = os.MkdirAll(secretHostDir, 0o755)
	missingSourcePath := filepath.Join(secretHostDir, "missing-usage.sqlite")

	targetDir := filepath.Join(t.TempDir(), "secret-v2-target")
	_ = os.MkdirAll(targetDir, 0o755)
	st, err := store.Open(filepath.Join(targetDir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	initBackfillRow(t, st, model.UpgradeHistoricalBackfill{
		Status:               model.UpgradeBackfillStatusPending,
		SourcePath:           missingSourcePath,
		SourceDBSHA256:       strings.Repeat("f", 64),
		SourceFingerprint:    "fp-redact-missing",
		HotWindowMS:          dayMS,
		HotCutoffTimestampMS: hotCutoff,
		SourceMinEventID:     1,
		SourceMaxEventID:     1,
		CursorSourceEventID:  0,
		TotalSourceEvents:    1,
		UpdatedAtMS:          hotCutoff,
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	w := NewUpgradeHistoricalBackfillWorker(st, UpgradeHistoricalBackfillOptions{
		BatchSize:          10,
		BatchInterval:      time.Millisecond,
		PauseRetryInterval: 5 * time.Second,
		InitialDelay:       -1,
		ForbiddenTargetDir: targetDir,
	})
	w.Start(ctx)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rec, found, getErr := upgradebackfill.New(st.SQLDB()).Get(context.Background())
		if getErr == nil && found && rec.Status == model.UpgradeBackfillStatusPaused && rec.FailedAttempts >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	w.Wait()

	rec, found, err := upgradebackfill.New(st.SQLDB()).Get(context.Background())
	if err != nil || !found {
		t.Fatalf("read backfill state: found=%v err=%v", found, err)
	}
	if rec.LastError == "" {
		t.Fatal("expected non-empty LastError for missing source")
	}
	for _, forbidden := range []string{secretHostDir, missingSourcePath, targetDir} {
		if strings.Contains(rec.LastError, forbidden) {
			t.Fatalf("persisted last_error leaked host path %q: %q", forbidden, rec.LastError)
		}
		if view := rec.ToStatusView(); strings.Contains(view.LastError, forbidden) {
			t.Fatalf("status view lastError leaked host path %q: %q", forbidden, view.LastError)
		}
	}

	// Verify helper strips embedded PathError / SQLite DSN host paths directly as well.
	pathErr := fmt.Errorf("%w: open sqlite source: open %s: permission denied", ErrBackfillSourceUnavailable, missingSourcePath)
	sanitized := sanitizeBackfillErrorMessage(pathErr.Error(), missingSourcePath, targetDir)
	for _, forbidden := range []string{secretHostDir, missingSourcePath, targetDir} {
		if strings.Contains(sanitized, forbidden) {
			t.Fatalf("sanitizeBackfillErrorMessage leaked %q in %q", forbidden, sanitized)
		}
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		unreadablePath, sha := createFrozenSourceDB(t, secretHostDir, "unreadable.sqlite", []sourceEventFixture{{
			ID: 1, EventHash: sha256StringHex("unreadable"), TimestampMS: day1 + 1000, Model: "gpt-5",
		}})
		if err := os.Chmod(unreadablePath, 0o000); err != nil {
			t.Fatalf("chmod unreadable: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadablePath, 0o600) })

		src := NewLocalReadOnlyBackfillSource(unreadablePath, targetDir)
		openErr := src.Open(context.Background(), sha)
		if openErr == nil {
			_ = src.Close()
			t.Fatal("expected error opening 0000 source file")
		}
		for _, forbidden := range []string{secretHostDir, unreadablePath, targetDir} {
			if strings.Contains(openErr.Error(), forbidden) {
				t.Fatalf("unreadable open error leaked host path %q: %q", forbidden, openErr.Error())
			}
		}
	}
}

func TestLocalReadOnlyBackfillSourceEnforcesAllowedSourceRootOnOpenAndRecheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory symlink test requires unix")
	}
	const dayMS = int64(86_400_000)
	day1 := time.Date(2025, 1, 5, 10, 0, 0, 0, time.UTC).UnixMilli()
	events := []sourceEventFixture{
		{ID: 1, EventHash: sha256StringHex("allowed-1"), TimestampMS: day1 + 1000, Model: "gpt-5", InputTokens: 10, TotalTokens: 10},
		{ID: 2, EventHash: sha256StringHex("allowed-2"), TimestampMS: day1 + 2000, Model: "gpt-5", InputTokens: 20, TotalTokens: 20},
	}

	t.Run("symlinked parent escaping allowedSourceRoot rejected on Open", func(t *testing.T) {
		allowedRoot := filepath.Join(t.TempDir(), "allowed")
		outsideDir := filepath.Join(t.TempDir(), "outside")
		if err := os.MkdirAll(allowedRoot, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outsideDir, 0o700); err != nil {
			t.Fatal(err)
		}
		_, sha := createFrozenSourceDB(t, outsideDir, "usage.sqlite", events)
		escapeLink := filepath.Join(allowedRoot, "escape")
		if err := os.Symlink(outsideDir, escapeLink); err != nil {
			t.Fatal(err)
		}
		escapedSourcePath := filepath.Join(escapeLink, "usage.sqlite")

		src := NewLocalReadOnlyBackfillSourceWithAllowedRoot(escapedSourcePath, t.TempDir(), allowedRoot)
		err := src.Open(context.Background(), sha)
		if !errors.Is(err, ErrBackfillSourceUnavailable) {
			_ = src.Close()
			t.Fatalf("Open via escaping parent symlink = %v, want ErrBackfillSourceUnavailable", err)
		}
	})

	t.Run("parent directory swapped to escaping symlink after Open rejected on ReadBatch and VerifyFinalIntegrity", func(t *testing.T) {
		allowedRoot := filepath.Join(t.TempDir(), "allowed")
		insideSub := filepath.Join(allowedRoot, "sub")
		outsideDir := filepath.Join(t.TempDir(), "outside")
		if err := os.MkdirAll(insideSub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outsideDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sourcePath, sha := createFrozenSourceDB(t, insideSub, "usage.sqlite", events)
		src := NewLocalReadOnlyBackfillSourceWithAllowedRoot(sourcePath, t.TempDir(), allowedRoot)
		if err := src.Open(context.Background(), sha); err != nil {
			t.Fatalf("Open inside allowedSourceRoot: %v", err)
		}
		t.Cleanup(func() { _ = src.Close() })

		// First batch succeeds while parent stays inside allowedRoot.
		rows, err := src.ReadBatch(context.Background(), 0, 2, day1+dayMS, 1)
		if err != nil || len(rows) != 1 {
			t.Fatalf("initial ReadBatch = (%d rows, %v), want 1 row", len(rows), err)
		}

		// Move the real subdirectory outside allowedRoot and replace it with a symlink.
		movedOutside := filepath.Join(outsideDir, "moved")
		if err := os.Rename(insideSub, movedOutside); err != nil {
			t.Fatalf("rename insideSub outside: %v", err)
		}
		if err := os.Symlink(movedOutside, insideSub); err != nil {
			t.Fatalf("symlink escaped parent: %v", err)
		}

		if _, err := src.ReadBatch(context.Background(), 1, 2, day1+dayMS, 1); !errors.Is(err, ErrBackfillSourceUnavailable) {
			t.Fatalf("ReadBatch after parent symlink escape = %v, want ErrBackfillSourceUnavailable", err)
		}
		if err := src.VerifyFinalIntegrity(context.Background(), sha); !errors.Is(err, ErrBackfillSourceUnavailable) {
			t.Fatalf("VerifyFinalIntegrity after parent symlink escape = %v, want ErrBackfillSourceUnavailable", err)
		}
	})
}
