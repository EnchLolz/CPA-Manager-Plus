package monitoring

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestAnalyticsClientsGroupingSanitizationAndRetentionTruncation(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)

	baseMS := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC).UnixMilli()
	lat1, lat2, lat3 := int64(200), int64(400), int64(600)

	ev1 := monitoringEvent("cli-1", baseMS+1000, "gpt-4o", "a1", "s1", false, 100, 20, 0, 0, 120, &lat1)
	ev1.ClientCategory = "codex-cli"
	ev1.UserAgent = "codex-cli/1.2.3 Bearer sk-secret-token-1234567890abcdef alice@example.com"

	ev2 := monitoringEvent("cli-2", baseMS+2000, "gpt-4o", "a1", "s1", true, 50, 10, 0, 0, 60, &lat2)
	ev2.ClientCategory = "codex-cli"
	ev2.UserAgent = "codex-cli/1.2.4 token=abc123def456ghi789jkl012mno345pqr678"

	ev3 := monitoringEvent("cli-3", baseMS+3000, "gpt-4o", "a1", "s1", false, 80, 20, 0, 0, 100, &lat3)
	ev3.ClientCategory = "codex-cli"
	ev3.UserAgent = "codex-cli/1.2.5"

	ev4 := monitoringEvent("cli-4", baseMS+4000, "gpt-4o", "a1", "s1", false, 90, 10, 0, 0, 100, nil)
	ev4.ClientCategory = "codex-cli"
	ev4.UserAgent = "codex-cli/1.2.6-extra-very-long-suffix-that-should-not-become-fourth-prefix"

	ev5 := monitoringEvent("cli-5", baseMS+5000, "claude-sonnet-4-5", "a1", "s1", false, 100, 50, 0, 0, 150, &lat1)
	ev5.ClientCategory = "" // empty category must map to "unknown"
	ev5.UserAgent = ""

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev1, ev2, ev3, ev4, ev5}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	svc := New(db, false)
	resp, err := svc.AnalyticsClients(ctx, AnalyticsClientsRequest{
		FromMS: baseMS,
		ToMS:   baseMS + 2*cubeHourMS,
	})
	if err != nil {
		t.Fatalf("AnalyticsClients: %v", err)
	}
	if resp.Coverage.IsTruncatedByRetention || resp.Coverage.FactRequests != 5 || resp.Coverage.RetainedRequests != 5 {
		t.Fatalf("coverage = %+v, want untruncated 5/5", resp.Coverage)
	}
	if resp.Coverage.RetentionStartMS == nil || *resp.Coverage.RetentionStartMS != baseMS+1000 {
		t.Fatalf("retention_start_ms = %v, want %d", resp.Coverage.RetentionStartMS, baseMS+1000)
	}
	if len(resp.Categories) != 2 {
		t.Fatalf("categories = %+v, want 2 entries", resp.Categories)
	}

	codex := resp.Categories[0]
	if codex.Category != "codex-cli" || codex.Calls != 4 || codex.FailedCalls != 1 || codex.TotalTokens != 380 {
		t.Fatalf("codex category = %+v", codex)
	}
	if math.Abs(codex.SuccessRate-75.0) > 1e-9 || math.Abs(codex.SharePct-80.0) > 1e-9 {
		t.Fatalf("codex rates = (success=%.2f share=%.2f), want (75, 80)", codex.SuccessRate, codex.SharePct)
	}
	if codex.AvgLatencyMS == nil || math.Abs(*codex.AvgLatencyMS-400.0) > 1e-9 {
		t.Fatalf("codex avg_latency_ms = %v, want 400", codex.AvgLatencyMS)
	}
	if len(codex.RawPrefixes) != 3 {
		t.Fatalf("codex raw_prefixes len = %d (%v), want 3", len(codex.RawPrefixes), codex.RawPrefixes)
	}
	for _, prefix := range codex.RawPrefixes {
		if len(prefix) > 64 {
			t.Fatalf("raw_prefix exceeds 64 bytes: %q", prefix)
		}
		if strings.Contains(prefix, "sk-secret") || strings.Contains(prefix, "alice@example.com") || strings.Contains(prefix, "abc123def456") {
			t.Fatalf("unsanitized secret leaked in raw_prefix: %q", prefix)
		}
	}

	unknown := resp.Categories[1]
	if unknown.Category != "unknown" || unknown.Calls != 1 || math.Abs(unknown.SharePct-20.0) > 1e-9 || len(unknown.RawPrefixes) != 0 {
		t.Fatalf("unknown category = %+v", unknown)
	}

	// Simulate retention pruning via deleted archive refs and verify truncation flag.
	if _, err := db.SQLDB().ExecContext(ctx, `
		insert into usage_event_identity_ledger (event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms)
		values ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', null, ?, ?, ?, ?),
		       ('bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', null, ?, ?, ?, ?);
		insert into usage_archive_runs (id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms)
		values ('run-ret-1', 'manual', 1, 'gzip-jsonl-v1', 'completed', ?, 9002, 2, ?, ?);
		insert into usage_archive_segments (run_id, sequence, status, file_name, first_event_id, last_event_id, min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes, content_sha256, event_hash_digest, created_at_ms)
		values ('run-ret-1', 1, 'verified', 'seg-ret-1.jsonl.gz', 9001, 9002, ?, ?, 2, 100, 50, 'sha', 'digest', ?);
		insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
		values ('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'run-ret-1', 1, 9001, ?, ?, ?),
		       ('bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 'run-ret-1', 1, 9002, ?, ?, ?);
	`,
		baseMS+500, baseMS, baseMS, baseMS,
		baseMS+600, baseMS, baseMS, baseMS,
		baseMS+cubeHourMS, baseMS, baseMS,
		baseMS+500, baseMS+600, baseMS,
		baseMS+500, baseMS, baseMS+1000,
		baseMS+600, baseMS, baseMS+1000,
	); err != nil {
		t.Fatalf("insert archive deleted refs: %v", err)
	}
	truncatedResp, err := svc.AnalyticsClients(ctx, AnalyticsClientsRequest{
		FromMS: baseMS,
		ToMS:   baseMS + 2*cubeHourMS,
	})
	if err != nil {
		t.Fatalf("AnalyticsClients(truncated): %v", err)
	}
	if !truncatedResp.Coverage.IsTruncatedByRetention || truncatedResp.Coverage.FactRequests != 7 || truncatedResp.Coverage.RetainedRequests != 5 {
		t.Fatalf("truncated coverage = %+v, want is_truncated=true fact=7 retained=5", truncatedResp.Coverage)
	}
	if truncatedResp.Coverage.AnalyticsCoverage == nil || truncatedResp.Coverage.AnalyticsCoverage.RawDeletedEventCount != 2 {
		t.Fatalf("analytics_coverage = %+v, want RawDeletedEventCount=2", truncatedResp.Coverage.AnalyticsCoverage)
	}
}

func TestAnalyticsClientsSanitizesStructuralPrefixesAndOmitsUnsafeSamples(t *testing.T) {
	ctx := t.Context()
	db := newMonitoringTestStore(t)
	from := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()
	ev1 := monitoringEvent("custom-agent", from, "gpt-5", "a1", "s1", false, 10, 5, 0, 0, 15, nil)
	ev1.UserAgent = "custom-client/1.0 (private-device) Bearer sk-secret-1234567890abcdef"
	ev2 := monitoringEvent("unsafe-only", from+1000, "gpt-5", "a1", "s1", false, 10, 5, 0, 0, 15, nil)
	ev2.UserAgent = "Bearer sk-secret-1234567890abcdef alice@example.com"
	ev3 := monitoringEvent("codex-desktop", from+2000, "gpt-5", "a1", "s1", false, 10, 5, 0, 0, 15, nil)
	ev3.UserAgent = "Codex Desktop/26.803.41515 (Mac OS 26.5.2; arm64)"
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev1, ev2, ev3}); err != nil {
		t.Fatal(err)
	}
	resp, err := New(db, false).AnalyticsClients(ctx, AnalyticsClientsRequest{FromMS: from, ToMS: from + cubeHourMS})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Categories) != 2 {
		t.Fatalf("categories = %+v, want 2 categories", resp.Categories)
	}
	byCat := make(map[string]AnalyticsClientCategoryRow, len(resp.Categories))
	for _, row := range resp.Categories {
		byCat[row.Category] = row
	}
	other := byCat["other"]
	if other.Calls != 2 || len(other.RawPrefixes) != 1 || other.RawPrefixes[0] != "custom-client/1.0" {
		t.Fatalf("other category = %+v, want 2 calls and [custom-client/1.0]", other)
	}
	codex := byCat["codex-cli"]
	if codex.Calls != 1 || len(codex.RawPrefixes) != 1 || codex.RawPrefixes[0] != "Codex Desktop/26.803.41515" {
		t.Fatalf("codex-cli category = %+v, want 1 call and [Codex Desktop/26.803.41515]", codex)
	}
}
