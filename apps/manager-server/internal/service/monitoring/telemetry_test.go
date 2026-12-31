package monitoring

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	usageeventrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func TestAnalyticsTelemetryEmptyResponseSerializesNonNullArrays(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	svc := New(db, false)

	fromMS := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	toMS := fromMS + 2*cubeHourMS

	resp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS: fromMS,
		ToMS:   toMS,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry empty: %v", err)
	}
	if resp.TPSMode != TelemetryTPSModeExcludeTTFT || resp.Dimension != TelemetryDimensionModel {
		t.Fatalf("defaults = (tps_mode=%q, dim=%q)", resp.TPSMode, resp.Dimension)
	}
	if resp.Window.Granularity != cubeGranularityHour || resp.Window.RequestedGranularity != cubeGranularityAuto {
		t.Fatalf("window = %+v", resp.Window)
	}
	if resp.Summary.TotalCalls != 0 || resp.Summary.Latency.Avg != nil || resp.Summary.TTFT.P50 != nil || resp.Summary.TPS.P95 != nil {
		t.Fatalf("summary = %+v, want zero counts and nil distributions", resp.Summary)
	}
	if resp.Movers.BaselineMode != BaselineModeUnavailable {
		t.Fatalf("movers baseline_mode = %q, want unavailable", resp.Movers.BaselineMode)
	}

	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	for _, field := range []string{"buckets", "by_dimension", "model_provider_matrix", "scatter", "failure_groups", "substitution_pairs"} {
		arr, ok := obj[field].([]any)
		if !ok || arr == nil {
			t.Fatalf("field %q = %#v, want non-null JSON array", field, obj[field])
		}
	}
	moversObj := obj["movers"].(map[string]any)
	for _, field := range []string{"risers", "fallers"} {
		arr, ok := moversObj[field].([]any)
		if !ok || arr == nil {
			t.Fatalf("movers.%s = %#v, want non-null JSON array", field, moversObj[field])
		}
	}
	covObj := obj["coverage"].(map[string]any)
	if v, exists := covObj["retention_start_ms"]; !exists || v != nil {
		t.Fatalf("coverage.retention_start_ms = (%v, exists=%v), want explicit null", v, exists)
	}

	// Span > 14 days with auto granularity selects day.
	longResp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS: fromMS,
		ToMS:   fromMS + 15*24*cubeHourMS,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry >14d: %v", err)
	}
	if longResp.Window.Granularity != cubeGranularityDay {
		t.Fatalf(">14d auto granularity = %q, want day", longResp.Window.Granularity)
	}
}

func TestAnalyticsTelemetryTPSModesAndReasoningTokens(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	baseMS := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()

	// 1. OpenAI streaming: output=100, reasoning=40 (inclusive -> effective 100), latency=1200, ttft=200
	//    exclude_ttft = 100 / 1.0 = 100; include_ttft = 100 / 1.2 = 83.333...
	e1 := monitoringEvent("tps-1", baseMS+1000, "gpt-5", "a1", "s1", false, 50, 100, 40, 0, 150, new(int64(1200)))
	e1.Provider = "openai"
	e1.AuthProviderSnapshot = "openai"
	e1.TTFTMS = new(int64(200))
	e1.Stream = new(true)

	// 2. Gemini streaming: output=60, reasoning=40 (separate -> effective 100), latency=2500, ttft=500
	//    exclude_ttft = 100 / 2.0 = 50; include_ttft = 100 / 2.5 = 40
	e2 := monitoringEvent("tps-2", baseMS+2000, "gemini-2.5-pro", "a2", "s2", false, 50, 60, 40, 0, 150, new(int64(2500)))
	e2.Provider = "gemini"
	e2.AuthProviderSnapshot = "gemini"
	e2.TTFTMS = new(int64(500))
	e2.Stream = new(true)

	// 3. Non-stream: excluded in exclude_ttft, included in include_ttft (100 / 1.0 = 100)
	e3 := monitoringEvent("tps-3", baseMS+3000, "gpt-5", "a1", "s1", false, 50, 100, 0, 0, 150, new(int64(1000)))
	e3.Provider = "openai"
	e3.AuthProviderSnapshot = "openai"
	e3.TTFTMS = new(int64(200))
	e3.Stream = new(false)

	// 4. Stream with ttft == 0: excluded in exclude_ttft, included in include_ttft (50 / 1.0 = 50)
	e4 := monitoringEvent("tps-4", baseMS+4000, "gpt-5", "a1", "s1", false, 50, 50, 0, 0, 100, new(int64(1000)))
	e4.Provider = "openai"
	e4.AuthProviderSnapshot = "openai"
	e4.TTFTMS = new(int64(0))
	e4.Stream = new(true)

	// 5. Stream with latency <= ttft: excluded in exclude_ttft, included in include_ttft (50 / 0.5 = 100)
	e5 := monitoringEvent("tps-5", baseMS+5000, "gpt-5", "a1", "s1", false, 50, 50, 0, 0, 100, new(int64(500)))
	e5.Provider = "openai"
	e5.AuthProviderSnapshot = "openai"
	e5.TTFTMS = new(int64(500))
	e5.Stream = new(true)

	// 6. Stream with output == 0: excluded in BOTH modes (never emits 0 TPS)
	e6 := monitoringEvent("tps-6", baseMS+6000, "gpt-5", "a1", "s1", false, 50, 0, 0, 0, 50, new(int64(1000)))
	e6.Provider = "openai"
	e6.AuthProviderSnapshot = "openai"
	e6.TTFTMS = new(int64(200))
	e6.Stream = new(true)

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{e1, e2, e3, e4, e5, e6}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	svc := New(db, false)
	exResp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:  baseMS,
		ToMS:    baseMS + cubeHourMS,
		TPSMode: TelemetryTPSModeExcludeTTFT,
	})
	if err != nil {
		t.Fatalf("exclude_ttft: %v", err)
	}
	if exResp.Summary.TPS.Samples != 2 {
		t.Fatalf("exclude_ttft samples = %d, want 2", exResp.Summary.TPS.Samples)
	}
	if exResp.Summary.TPS.Avg == nil || math.Abs(*exResp.Summary.TPS.Avg-75.0) > 1e-9 {
		t.Fatalf("exclude_ttft avg = %v, want 75", exResp.Summary.TPS.Avg)
	}
	if exResp.Summary.TPS.P50 == nil || math.Abs(*exResp.Summary.TPS.P50-75.0) > 1e-9 {
		t.Fatalf("exclude_ttft p50 = %v, want 75", exResp.Summary.TPS.P50)
	}
	// Scatter contains events with ttft > 0 && latency > 0: e1, e2, e3, e5, e6 (e4 has ttft=0).
	if len(exResp.Scatter) != 5 {
		t.Fatalf("scatter len = %d, want 5", len(exResp.Scatter))
	}
	for _, pt := range exResp.Scatter {
		if pt.TPS != nil && *pt.TPS <= 0 {
			t.Fatalf("scatter point emitted non-positive TPS: %+v", pt)
		}
	}

	inResp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:  baseMS,
		ToMS:    baseMS + cubeHourMS,
		TPSMode: TelemetryTPSModeIncludeTTFT,
	})
	if err != nil {
		t.Fatalf("include_ttft: %v", err)
	}
	if inResp.Summary.TPS.Samples != 5 {
		t.Fatalf("include_ttft samples = %d, want 5", inResp.Summary.TPS.Samples)
	}
	wantInAvg := ((100.0 / 1.2) + 40.0 + 100.0 + 50.0 + 100.0) / 5.0
	if inResp.Summary.TPS.Avg == nil || math.Abs(*inResp.Summary.TPS.Avg-wantInAvg) > 1e-6 {
		t.Fatalf("include_ttft avg = %v, want %.6f", inResp.Summary.TPS.Avg, wantInAvg)
	}
	// Repeated call with non-nil IncludeFailed produces identical seed & output.
	r1, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:  baseMS,
		ToMS:    baseMS + cubeHourMS,
		TPSMode: TelemetryTPSModeExcludeTTFT,
		Filters: Filters{IncludeFailed: new(true)},
	})
	if err != nil {
		t.Fatalf("repeat 1: %v", err)
	}
	r2, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:  baseMS,
		ToMS:    baseMS + cubeHourMS,
		TPSMode: TelemetryTPSModeExcludeTTFT,
		Filters: Filters{IncludeFailed: new(true)},
	})
	if err != nil {
		t.Fatalf("repeat 2: %v", err)
	}
	if *r1.Summary.TPS.P95 != *r2.Summary.TPS.P95 || len(r1.Scatter) != len(r2.Scatter) {
		t.Fatalf("repeat mismatch: %+v vs %+v", r1.Summary.TPS, r2.Summary.TPS)
	}
}

func TestAnalyticsTelemetryFailureLanesNoFailBodyAndSubstitutionPairs(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	baseMS := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()

	insertFailRow := func(id string, tsOffset int64, status int, code, summary, body string) {
		sum := sha256.Sum256([]byte(id))
		ts := baseMS + tsOffset
		if _, err := db.SQLDB().ExecContext(ctx, `
			insert into usage_events (
				event_hash, timestamp_ms, timestamp, model, requested_model, resolved_model, response_model,
				provider, auth_provider_snapshot, auth_file_snapshot, endpoint, method, path,
				input_tokens, output_tokens, total_tokens, latency_ms, failed, fail_status_code,
				fail_code, fail_summary, fail_body, created_at_ms
			) values (?, ?, '2026-12-20T12:00:00Z', 'gpt-4o', 'gpt-4o', 'gpt-4o-resolved', 'gpt-4o-resolved',
				'openai', 'openai', 'cred-alpha.json', 'POST /v1/chat/completions', 'POST', '/v1/chat/completions',
				20, 0, 20, 300, 1, ?, ?, ?, ?, ?)
		`, hex.EncodeToString(sum[:]), ts, status, code, summary, body, ts); err != nil {
			t.Fatalf("insert fail row %s: %v", id, err)
		}
	}

	// Insert directly into SQLite so fail_summary stays genuinely empty for f3..f5 while fail_body holds sentinels.
	// stream_truncated with synthetic status 500 MUST land in stream_truncated, NOT upstream_5xx.
	insertFailRow("fl-1", 1000, 500, "stream_truncated", "upstream disconnected Bearer sk-secret-abc123 "+strings.Repeat("x", 240), "SENSITIVE_FAIL_BODY_SENTINEL_1")
	insertFailRow("fl-2", 2000, 429, "force_cooldown", `forced cooldown active at https://private-http.example/v1?tenant=secret (HTTP://private-uppercase.example) "wss://private-wss.example/stream" <ws://private-ws.example> [//private-relative.example/v1]`, "SENSITIVE_FAIL_BODY_SENTINEL_2")
	insertFailRow("fl-3", 3000, 429, "code_429", "", "SENSITIVE_FAIL_BODY_SENTINEL_3") // empty summary must NOT wipe f2's latest non-empty summary
	insertFailRow("fl-4", 4000, 502, "bad_gateway", "", "SENSITIVE_FAIL_BODY_SENTINEL_4")
	insertFailRow("fl-5", 5000, 400, "custom_tenant_slug", "", "SENSITIVE_FAIL_BODY_SENTINEL_5")
	insertFailRow("fl-6", 5500, 400, "code_14018", "", "SENSITIVE_FAIL_BODY_SENTINEL_6")

	// Substitution pair mismatch (matches_resolved = false).
	sMismatch := monitoringEvent("sub-1", baseMS+6000, "gpt-4o", "a1", "s1", false, 20, 10, 0, 0, 30, new(int64(200)))
	sMismatch.Provider = "anthropic"
	sMismatch.AuthProviderSnapshot = "anthropic"
	sMismatch.RequestedModel = "gpt-4o"
	sMismatch.ResolvedModel = "gpt-4o-resolved"
	sMismatch.ResponseModel = "claude-haiku-unexpected"

	// Missing response_model.
	sMissing := monitoringEvent("sub-2", baseMS+7000, "gpt-4o", "a1", "s1", false, 20, 10, 0, 0, 30, new(int64(200)))
	sMissing.Provider = "openai"
	sMissing.AuthProviderSnapshot = "openai"
	sMissing.RequestedModel = "gpt-4o"
	sMissing.ResponseModel = "   "

	// Exact case-insensitive match -> neither missing nor substitution.
	sExact := monitoringEvent("sub-3", baseMS+8000, "gpt-4o", "a1", "s1", false, 20, 10, 0, 0, 30, new(int64(200)))
	sExact.Provider = "openai"
	sExact.AuthProviderSnapshot = "openai"
	sExact.RequestedModel = "GPT-4O"
	sExact.ResponseModel = "gpt-4o"

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{sMismatch, sMissing, sExact}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	svc := New(db, false)
	resp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    baseMS,
		ToMS:      baseMS + cubeHourMS,
		Dimension: TelemetryDimensionCredential,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}

	rawJSON, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if strings.Contains(string(rawJSON), "SENSITIVE_FAIL_BODY_SENTINEL") || strings.Contains(string(rawJSON), "sk-secret-abc123") {
		t.Fatalf("response leaked fail_body or secret: %s", string(rawJSON))
	}
	for _, fragment := range []string{"private-", "tenant=secret", "custom_tenant_slug", "code_14018"} {
		if strings.Contains(string(rawJSON), fragment) {
			t.Errorf("response leaked %q: %s", fragment, rawJSON)
		}
	}

	if len(resp.Buckets) != 1 {
		t.Fatalf("buckets len = %d, want 1", len(resp.Buckets))
	}
	b := resp.Buckets[0]
	if b.StreamTruncated != 1 || b.ForceCooldown != 1 || b.RateLimit429 != 1 || b.Upstream5xx != 1 || b.OtherFailed != 2 {
		t.Fatalf("failure lanes = %+v, want 2 other failures and 1 in each other lane", b)
	}
	if b.FailedCalls != 6 {
		t.Fatalf("failed_calls = %d, want 6", b.FailedCalls)
	}

	if len(resp.FailureGroups) != 1 {
		t.Fatalf("failure_groups = %+v, want 1 group", resp.FailureGroups)
	}
	fg := resp.FailureGroups[0]
	if fg.Credential != "cred-alpha.json" || fg.Calls != 6 || math.Abs(fg.SharePct-100.0) > 1e-9 {
		t.Fatalf("failure group = %+v", fg)
	}
	wantSummary := `forced cooldown active at [redacted-url] ([redacted-url]) "[redacted-url]" <[redacted-url]> [[redacted-url]]`
	if fg.SampleSummary != wantSummary {
		t.Fatalf("sample_summary = %q, want %q", fg.SampleSummary, wantSummary)
	}
	if want := (map[string]int64{"stream_truncated": 1, "force_cooldown": 1, "code_429": 1, "bad_gateway": 1}); !reflect.DeepEqual(fg.FailCodeCounts, want) {
		t.Fatalf("fail_code_counts = %v, want %v", fg.FailCodeCounts, want)
	}
	// Verify long summary truncation <= 200 chars.
	trunc := sanitizeTelemetryFailSummary("upstream error " + strings.Repeat("a", 250))
	if utf8.RuneCountInString(trunc) > telemetryMaxSummaryRunes || len(trunc) > telemetryMaxSummaryRunes {
		t.Fatalf("truncated summary exceeded 200 chars: len=%d runes=%d", len(trunc), utf8.RuneCountInString(trunc))
	}

	// Substitution pairs & missing response_model.
	if resp.Coverage.MissingResponseModelCalls != 1 {
		t.Fatalf("missing_response_model_calls = %d, want 1", resp.Coverage.MissingResponseModelCalls)
	}
	if len(resp.SubstitutionPairs) != 2 {
		t.Fatalf("substitution_pairs = %+v, want 2", resp.SubstitutionPairs)
	}
	var sawMatch, sawMismatch bool
	for _, pair := range resp.SubstitutionPairs {
		if pair.ResponseModel == "gpt-4o-resolved" && pair.Calls == 6 && pair.MatchesResolved {
			sawMatch = true
		}
		if pair.ResponseModel == "claude-haiku-unexpected" && pair.Calls == 1 && !pair.MatchesResolved {
			sawMismatch = true
		}
	}
	if !sawMatch || !sawMismatch {
		t.Fatalf("substitution_pairs missing expected entries: %+v", resp.SubstitutionPairs)
	}

	// Verify model_provider_matrix captures (gpt-4o, openai), (GPT-4O, openai), and (gpt-4o, anthropic).
	if len(resp.ModelProviderMatrix) != 3 {
		t.Fatalf("model_provider_matrix = %+v, want 3", resp.ModelProviderMatrix)
	}
	// Verify credential dimension breakdown works.
	if len(resp.ByDimension) < 1 || resp.ByDimension[0].Key != "cred-alpha.json" {
		t.Fatalf("by_dimension(credential) = %+v", resp.ByDimension)
	}
}

func TestAnalyticsTelemetryDenoisedMoversAndCubePath(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	fromMS := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	spanMS := 6 * cubeHourMS
	prevStart := fromMS - spanMS

	var events []usage.Event
	seq := 0
	addEvents := func(startMS int64, hours int, perHour int, model string) {
		for h := range hours {
			for i := range perHour {
				seq++
				ev := monitoringEvent(
					fmt.Sprintf("mv-%d", seq),
					startMS+int64(h)*cubeHourMS+int64(i)*1000+100,
					model, "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)),
				)
				ev.Provider = "openai"
				ev.AuthProviderSnapshot = "openai"
				events = append(events, ev)
			}
		}
	}

	// noisy-low: prev=3, curr=7 (peak=7 < 10, delta=4 < 5) -> MUST be dropped
	addEvents(prevStart, 3, 1, "noisy-low")
	addEvents(fromMS, 7, 1, "noisy-low")
	// noisy-small-delta: prev=12, curr=15 (delta=3 < 5) -> MUST be dropped
	addEvents(prevStart, 6, 2, "noisy-small-delta")
	addEvents(fromMS, 6, 2, "noisy-small-delta")
	addEvents(fromMS, 3, 1, "noisy-small-delta")
	// real-riser: prev=12 (2/hr), curr=60 (10/hr) -> MUST appear as normal riser
	addEvents(prevStart, 6, 2, "real-riser")
	addEvents(fromMS, 6, 10, "real-riser")
	// real-faller: prev=60 (10/hr), curr=12 (2/hr) -> MUST appear as normal faller
	addEvents(prevStart, 6, 10, "real-faller")
	addEvents(fromMS, 6, 2, "real-faller")
	// new-model: prev=0, curr=12 -> MUST appear as new riser
	addEvents(fromMS, 6, 2, "new-model")
	// silent-model: prev=12, curr=0 -> MUST appear as silent faller
	addEvents(prevStart, 6, 2, "silent-model")

	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	// Populate hourly cube so mover baseline query hits the fast cube path.
	catchUpMonitoringCube(t, ctx, db, fromMS+spanMS)

	svc := New(db, false)
	resp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    fromMS,
		ToMS:      fromMS + spanMS,
		Dimension: TelemetryDimensionModel,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}
	if resp.Movers.BaselineMode != BaselineModeRobust {
		t.Fatalf("baseline_mode = %q, want robust", resp.Movers.BaselineMode)
	}

	risers := make(map[string]AnalyticsTelemetryMover)
	for _, m := range resp.Movers.Risers {
		risers[m.Key] = m
	}
	fallers := make(map[string]AnalyticsTelemetryMover)
	for _, m := range resp.Movers.Fallers {
		fallers[m.Key] = m
	}

	for _, noisy := range []string{"noisy-low", "noisy-small-delta"} {
		if _, ok := risers[noisy]; ok {
			t.Fatalf("noisy model %q leaked into risers: %+v", noisy, risers[noisy])
		}
		if _, ok := fallers[noisy]; ok {
			t.Fatalf("noisy model %q leaked into fallers: %+v", noisy, fallers[noisy])
		}
	}
	if m, ok := risers["real-riser"]; !ok || m.Kind != "normal" || m.Direction != "riser" || m.ZScore == nil {
		t.Fatalf("real-riser = (%+v, ok=%v)", m, ok)
	}
	if m, ok := risers["new-model"]; !ok || m.Kind != "new" || m.Direction != "riser" || m.DeltaPct != nil || m.ZScore != nil {
		t.Fatalf("new-model = (%+v, ok=%v)", m, ok)
	}
	if len(resp.Movers.Risers) < 2 || resp.Movers.Risers[0].Key != "real-riser" || resp.Movers.Risers[1].Key != "new-model" {
		t.Fatalf("risers order = %+v, want established real-riser ahead of new-model", resp.Movers.Risers)
	}
	if m, ok := fallers["real-faller"]; !ok || m.Kind != "normal" || m.Direction != "faller" || m.ZScore == nil {
		t.Fatalf("real-faller = (%+v, ok=%v)", m, ok)
	}
	if m, ok := fallers["silent-model"]; !ok || m.Kind != "silent" || m.Direction != "faller" || m.ZScore == nil {
		t.Fatalf("silent-model = (%+v, ok=%v)", m, ok)
	}
}

func TestAnalyticsTelemetryRetentionCoverageHonesty(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	baseMS := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC).UnixMilli()

	ev := monitoringEvent("ret-tel-1", baseMS+1000, "gpt-4o", "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(150)))
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	if _, err := db.SQLDB().ExecContext(ctx, `
		insert into usage_event_identity_ledger (event_hash, raw_event_id, timestamp_ms, bucket_ms, first_seen_at_ms, updated_at_ms)
		values ('cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc', null, ?, ?, ?, ?),
		       ('dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd', null, ?, ?, ?, ?);
		insert into usage_archive_runs (id, mode, schema_version, format, status, cutoff_timestamp_ms, target_event_id, event_count, created_at_ms, updated_at_ms)
		values ('run-tel-1', 'manual', 1, 'gzip-jsonl-v1', 'completed', ?, 9002, 2, ?, ?);
		insert into usage_archive_segments (run_id, sequence, status, file_name, first_event_id, last_event_id, min_timestamp_ms, max_timestamp_ms, event_count, uncompressed_bytes, compressed_bytes, content_sha256, event_hash_digest, created_at_ms)
		values ('run-tel-1', 1, 'verified', 'seg-tel-1.jsonl.gz', 9001, 9002, ?, ?, 2, 100, 50, 'sha', 'digest', ?);
		insert into usage_archive_event_refs (event_hash, run_id, segment_sequence, raw_event_id, timestamp_ms, archived_at_ms, raw_deleted_at_ms)
		values ('cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc', 'run-tel-1', 1, 9001, ?, ?, ?),
		       ('dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd', 'run-tel-1', 1, 9002, ?, ?, ?);
	`,
		baseMS+200, baseMS, baseMS, baseMS,
		baseMS+300, baseMS, baseMS, baseMS,
		baseMS+cubeHourMS, baseMS, baseMS,
		baseMS+200, baseMS+300, baseMS,
		baseMS+200, baseMS, baseMS+1000,
		baseMS+300, baseMS, baseMS+1000,
	); err != nil {
		t.Fatalf("insert archive refs: %v", err)
	}

	svc := New(db, false)
	resp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS: baseMS,
		ToMS:   baseMS + cubeHourMS,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry(truncated): %v", err)
	}
	if !resp.Coverage.IsTruncatedByRetention || resp.Coverage.FactRequests != 3 || resp.Coverage.RetainedRequests != 1 {
		t.Fatalf("coverage = %+v, want truncated fact=3 retained=1", resp.Coverage)
	}
	if resp.Coverage.RetentionStartMS == nil || *resp.Coverage.RetentionStartMS != baseMS+1000 {
		t.Fatalf("retention_start_ms = %v, want %d", resp.Coverage.RetentionStartMS, baseMS+1000)
	}
	if resp.Coverage.AnalyticsCoverage == nil || resp.Coverage.AnalyticsCoverage.RawDeletedEventCount != 2 || resp.Coverage.AnalyticsCoverage.Mode != "mixed" {
		t.Fatalf("analytics_coverage = %+v", resp.Coverage.AnalyticsCoverage)
	}
}

func TestAnalyticsTelemetry100kRowsScaleAndBounds(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	sqlDB := db.SQLDB()

	fromMS := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC).UnixMilli()
	const totalRows = 100_000
	toMS := fromMS + 24*cubeHourMS

	if _, err := sqlDB.ExecContext(ctx, `PRAGMA synchronous = OFF; PRAGMA journal_mode = WAL;`); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	stmt, err := tx.PrepareContext(ctx, `
		insert into usage_events (
			event_hash, timestamp_ms, timestamp, model, requested_model, resolved_model, response_model,
			provider, auth_provider_snapshot, auth_file_snapshot, endpoint, method, path,
			input_tokens, output_tokens, reasoning_tokens, total_tokens,
			latency_ms, ttft_ms, stream, failed, fail_status_code, fail_code, fail_summary, fail_body,
			created_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'POST /v1/chat/completions', 'POST', '/v1/chat/completions', ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, 'HIDDEN_BODY', ?)
	`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("prepare: %v", err)
	}

	models := make([]string, 120)
	for i := range models {
		models[i] = fmt.Sprintf("model-%03d", i)
	}
	providers := []string{"openai", "anthropic", "gemini"}

	for i := range totalRows {
		var hashBuf [32]byte
		hashBuf[0] = byte(i)
		hashBuf[1] = byte(i >> 8)
		hashBuf[2] = byte(i >> 16)
		hashBuf[3] = byte(i >> 24)
		sum := sha256.Sum256(hashBuf[:])
		evHash := hex.EncodeToString(sum[:])

		ts := fromMS + int64(i%86_400)*1000
		m := models[i%len(models)]
		p := providers[i%len(providers)]
		cred := fmt.Sprintf("cred-%03d.json", i%80)
		respModel := m
		if i%10 == 0 {
			respModel = fmt.Sprintf("alt-%03d", i%110)
		}
		lat := int64(150 + (i % 2000))
		ttft := int64(40 + (i % 100))
		failed := 0
		var statusCode any
		failCode := ""
		failSummary := ""
		if i%20 == 0 {
			failed = 1
			statusCode = 429
			failCode = "rate_limited"
			failSummary = "rate limited by upstream"
		}
		if _, err := stmt.ExecContext(ctx,
			evHash, ts, "2026-12-18T00:00:00Z", m, m, m, respModel,
			p, p, cred,
			100, 80, 0, 180,
			lat, ttft, failed, statusCode, failCode, failSummary,
			ts,
		); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			t.Fatalf("exec row %d: %v", i, err)
		}
	}
	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		t.Fatalf("close stmt: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit 100k rows: %v", err)
	}

	svc := New(db, false)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	resp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    fromMS,
		ToMS:      toMS,
		Dimension: TelemetryDimensionModel,
	})
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("AnalyticsTelemetry 100k: %v", err)
	}

	t.Logf("100k telemetry: elapsed=%v total_alloc_delta_bytes=%d mallocs_delta=%d buckets=%d dims=%d matrix=%d scatter=%d failure_groups=%d sub_pairs=%d",
		elapsed,
		after.TotalAlloc-before.TotalAlloc,
		after.Mallocs-before.Mallocs,
		len(resp.Buckets),
		len(resp.ByDimension),
		len(resp.ModelProviderMatrix),
		len(resp.Scatter),
		len(resp.FailureGroups),
		len(resp.SubstitutionPairs),
	)

	if resp.Summary.TotalCalls != totalRows {
		t.Fatalf("total_calls = %d, want %d", resp.Summary.TotalCalls, totalRows)
	}
	if !resp.Summary.Latency.Sampled {
		t.Fatalf("summary.latency.sampled = false, want true")
	}
	if len(resp.Scatter) > telemetryScatterCap {
		t.Fatalf("len(scatter) = %d > %d", len(resp.Scatter), telemetryScatterCap)
	}
	if len(resp.FailureGroups) > telemetryMaxFailureGroups {
		t.Fatalf("len(failure_groups) = %d > %d", len(resp.FailureGroups), telemetryMaxFailureGroups)
	}
	if len(resp.SubstitutionPairs) > telemetryMaxSubstitutionPairs {
		t.Fatalf("len(substitution_pairs) = %d > %d", len(resp.SubstitutionPairs), telemetryMaxSubstitutionPairs)
	}
	if len(resp.ByDimension) > telemetryMaxDimensionRows {
		t.Fatalf("len(by_dimension) = %d > %d", len(resp.ByDimension), telemetryMaxDimensionRows)
	}
	if len(resp.ModelProviderMatrix) > telemetryMaxMatrixRows {
		t.Fatalf("len(model_provider_matrix) = %d > %d", len(resp.ModelProviderMatrix), telemetryMaxMatrixRows)
	}
	if len(resp.Movers.Risers) > telemetryMaxMoversPerSide || len(resp.Movers.Fallers) > telemetryMaxMoversPerSide {
		t.Fatalf("movers exceeded side cap: risers=%d fallers=%d", len(resp.Movers.Risers), len(resp.Movers.Fallers))
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal 100k response: %v", err)
	}
	if strings.Contains(string(raw), "HIDDEN_BODY") {
		t.Fatalf("100k telemetry response leaked fail_body")
	}
}

func TestAnalyticsTelemetryHighCardinalityBoundsAndExactSummary(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	sqlDB := db.SQLDB()

	fromMS := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	toMS := fromMS + cubeHourMS
	const uniqueModels = 5_000

	if _, err := sqlDB.ExecContext(ctx, `PRAGMA synchronous = OFF; PRAGMA journal_mode = WAL;`); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	stmt, err := tx.PrepareContext(ctx, `
		insert into usage_events (
			event_hash, timestamp_ms, timestamp, model, requested_model, resolved_model, response_model,
			provider, auth_provider_snapshot, auth_file_snapshot, endpoint, method, path,
			input_tokens, output_tokens, reasoning_tokens, total_tokens,
			latency_ms, ttft_ms, stream, failed, fail_status_code, fail_code, fail_summary, fail_body,
			created_at_ms
		) values (?, ?, '2026-12-20T00:00:00Z', ?, ?, ?, ?, ?, ?, ?, 'POST /v1/chat/completions', 'POST', '/v1/chat/completions',
			50, 20, 0, 70, ?, ?, 1, 1, ?, ?, ?, 'HIDDEN_HIGH_CARD_BODY', ?)
	`)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("prepare: %v", err)
	}

	longSummary := "upstream failure " + strings.Repeat("z", 260)
	for i := range uniqueModels {
		var hashBuf [32]byte
		hashBuf[0] = byte(i)
		hashBuf[1] = byte(i >> 8)
		hashBuf[2] = byte(i >> 16)
		hashBuf[3] = byte(i >> 24)
		sum := sha256.Sum256(hashBuf[:])
		ts := fromMS + int64(i%3000)*1000
		model := fmt.Sprintf("hc-model-%04d", i)
		respModel := fmt.Sprintf("hc-resp-%04d", i)
		provider := fmt.Sprintf("hc-prov-%02d", i%40)
		cred := fmt.Sprintf("hc-cred-%04d.json", i)
		status := 400 + (i % 100)
		failCode := fmt.Sprintf("fc_%03d", i%100)
		if _, err := stmt.ExecContext(ctx,
			hex.EncodeToString(sum[:]), ts, model, model, model, respModel,
			provider, provider, cred,
			int64(100+(i%500)), int64(20+(i%50)),
			status, failCode, longSummary, ts,
		); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			t.Fatalf("exec row %d: %v", i, err)
		}
	}
	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		t.Fatalf("close stmt: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	svc := New(db, false)
	resp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    fromMS,
		ToMS:      toMS,
		Dimension: TelemetryDimensionModel,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry high cardinality: %v", err)
	}
	if resp.Summary.TotalCalls != uniqueModels || resp.Summary.FailedCalls != uniqueModels {
		t.Fatalf("summary counts = (total=%d failed=%d), want %d", resp.Summary.TotalCalls, resp.Summary.FailedCalls, uniqueModels)
	}
	if len(resp.ByDimension) > telemetryMaxDimensionRows {
		t.Fatalf("len(by_dimension) = %d > %d", len(resp.ByDimension), telemetryMaxDimensionRows)
	}
	if len(resp.ModelProviderMatrix) > telemetryMaxMatrixRows {
		t.Fatalf("len(model_provider_matrix) = %d > %d", len(resp.ModelProviderMatrix), telemetryMaxMatrixRows)
	}
	if len(resp.FailureGroups) > telemetryMaxFailureGroups {
		t.Fatalf("len(failure_groups) = %d > %d", len(resp.FailureGroups), telemetryMaxFailureGroups)
	}
	if len(resp.SubstitutionPairs) > telemetryMaxSubstitutionPairs {
		t.Fatalf("len(substitution_pairs) = %d > %d", len(resp.SubstitutionPairs), telemetryMaxSubstitutionPairs)
	}
	for _, fg := range resp.FailureGroups {
		if utf8.RuneCountInString(fg.SampleSummary) > telemetryMaxSummaryRunes || len(fg.SampleSummary) > telemetryMaxSummaryRunes {
			t.Fatalf("failure group sample_summary exceeded cap: runes=%d bytes=%d", utf8.RuneCountInString(fg.SampleSummary), len(fg.SampleSummary))
		}
	}

	// The per-group status codes are capped, and only public fail codes are counted.
	t.Run("failure group status cap and public fail codes", func(t *testing.T) {
		groupDB := newMonitoringTestStore(t)
		events := make([]usage.Event, 0, 80)
		publicCodes := []string{"credits_exhausted", "context_canceled", "overloaded_error", "rate_limit_exceeded", "model_not_allowed", "no_available_channel", "admission_rejected", "model_not_found", "server_error", "code_429"}
		for i := range 80 {
			ev := monitoringEvent(
				fmt.Sprintf("fg-cap-%02d", i),
				fromMS+int64(i)*1000+100,
				"hot-model", "a1", "s1", true, 10, 0, 0, 0, 10, new(int64(200)),
			)
			ev.Provider = "openai"
			ev.AuthProviderSnapshot = "openai"
			ev.AuthFileSnapshot = "hot-cred.json"
			ev.FailStatusCode = 400 + i
			ev.FailCode = fmt.Sprintf("hot_fc_%02d", i)
			if i < len(publicCodes) {
				ev.FailCode = publicCodes[i]
			}
			ev.FailSummary = longSummary
			events = append(events, ev)
		}
		if _, err := groupDB.UsageEvents.InsertBatch(ctx, events); err != nil {
			t.Fatalf("InsertBatch: %v", err)
		}
		groupResp, err := New(groupDB, false).AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
			FromMS:    fromMS,
			ToMS:      toMS,
			Dimension: TelemetryDimensionModel,
		})
		if err != nil {
			t.Fatalf("AnalyticsTelemetry(code caps): %v", err)
		}
		if len(groupResp.FailureGroups) != 1 {
			t.Fatalf("len(failure_groups) = %d, want 1", len(groupResp.FailureGroups))
		}
		fg := groupResp.FailureGroups[0]
		if fg.Calls != 80 {
			t.Fatalf("fg.Calls = %d, want 80", fg.Calls)
		}
		if len(fg.StatusCodeCounts) != telemetryMaxStatusFailCodeKeys {
			t.Fatalf("len(status_code_counts) = %d, want %d", len(fg.StatusCodeCounts), telemetryMaxStatusFailCodeKeys)
		}
		if len(fg.FailCodeCounts) != len(publicCodes) {
			t.Fatalf("fail_code_counts = %v, want only %v", fg.FailCodeCounts, publicCodes)
		}
		for _, code := range publicCodes {
			if fg.FailCodeCounts[code] != 1 {
				t.Fatalf("fail_code_counts[%q] = %d, want 1", code, fg.FailCodeCounts[code])
			}
		}
		if utf8.RuneCountInString(fg.SampleSummary) > telemetryMaxSummaryRunes || len(fg.SampleSummary) > telemetryMaxSummaryRunes {
			t.Fatalf("fg.SampleSummary exceeded cap: runes=%d bytes=%d", utf8.RuneCountInString(fg.SampleSummary), len(fg.SampleSummary))
		}
	})
}

func TestAnalyticsTelemetryMoverMinDeltaUsesRobustBaseline(t *testing.T) {
	baseMS := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	prevCounts := []int64{1, 1, 1, 1, 100}
	baseline, _, mode := computeRobustBaselineAndDispersion(104, []float64{1, 1, 1, 1, 100}, nil, false)
	if mode != BaselineModeRobust || math.Abs(baseline-6.5) > 1e-9 {
		t.Fatalf("robust baseline = (%.4f, mode=%q), want (6.5, robust)", baseline, mode)
	}

	currentDims := map[string]int64{
		"spike-noise": 10,
		"real-change": 12,
	}
	prevRows := make([]usageeventrepo.TelemetryDimensionBucketRow, 0, len(prevCounts)*2)
	for idx, calls := range prevCounts {
		bucketMS := baseMS + int64(idx)*cubeHourMS
		prevRows = append(prevRows,
			usageeventrepo.TelemetryDimensionBucketRow{BucketMS: bucketMS, Key: "spike-noise", Calls: calls},
			usageeventrepo.TelemetryDimensionBucketRow{BucketMS: bucketMS, Key: "real-change", Calls: calls},
		)
	}

	movers, err := buildTelemetryMovers(t.Context(), TelemetryDimensionModel, currentDims, prevRows, cubeGranularityHour, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if movers.BaselineMode != BaselineModeRobust {
		t.Fatalf("baseline_mode = %q, want robust", movers.BaselineMode)
	}
	for _, m := range append(append([]AnalyticsTelemetryMover(nil), movers.Risers...), movers.Fallers...) {
		if m.Key == "spike-noise" {
			t.Fatalf("spike-noise leaked into movers despite |delta|=3.5 < 5: %+v", m)
		}
	}
	if len(movers.Risers) != 1 || movers.Risers[0].Key != "real-change" || math.Abs(movers.Risers[0].DeltaCalls-5.5) > 1e-9 {
		t.Fatalf("risers = %+v, want single real-change with delta=5.5", movers.Risers)
	}
}

func TestAnalyticsTelemetryMoversUnavailableBaselineModes(t *testing.T) {
	ctx := context.Background()

	t.Run("empty previous window", func(t *testing.T) {
		db := newMonitoringTestStore(t)
		fromMS := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC).UnixMilli()
		events := make([]usage.Event, 0, 12)
		for i := range 12 {
			ev := monitoringEvent(
				fmt.Sprintf("empty-prev-%d", i),
				fromMS+int64(i)*1000+100,
				"brand-new-model", "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)),
			)
			ev.Provider = "openai"
			ev.AuthProviderSnapshot = "openai"
			events = append(events, ev)
		}
		if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
			t.Fatalf("InsertBatch: %v", err)
		}
		resp, err := New(db, false).AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
			FromMS:    fromMS,
			ToMS:      fromMS + 2*cubeHourMS,
			Dimension: TelemetryDimensionModel,
		})
		if err != nil {
			t.Fatalf("AnalyticsTelemetry: %v", err)
		}
		if resp.Movers.BaselineMode != BaselineModeUnavailable {
			t.Fatalf("baseline_mode = %q, want unavailable", resp.Movers.BaselineMode)
		}
		if len(resp.Movers.Fallers) != 0 {
			t.Fatalf("fallers = %+v, want empty", resp.Movers.Fallers)
		}
		if len(resp.Movers.Risers) != 1 || resp.Movers.Risers[0].Key != "brand-new-model" || resp.Movers.Risers[0].Kind != "new" {
			t.Fatalf("risers = %+v, want brand-new-model with kind=new", resp.Movers.Risers)
		}
	})

	t.Run("prevFromMS non-positive", func(t *testing.T) {
		db := newMonitoringTestStore(t)
		fromMS := cubeHourMS
		toMS := 3 * cubeHourMS // prevFromMS = -cubeHourMS <= 0
		events := make([]usage.Event, 0, 12)
		for i := range 12 {
			ev := monitoringEvent(
				fmt.Sprintf("early-epoch-%d", i),
				fromMS+int64(i)*1000+100,
				"early-epoch-model", "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)),
			)
			ev.Provider = "openai"
			ev.AuthProviderSnapshot = "openai"
			events = append(events, ev)
		}
		if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
			t.Fatalf("InsertBatch: %v", err)
		}
		resp, err := New(db, false).AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
			FromMS:    fromMS,
			ToMS:      toMS,
			Dimension: TelemetryDimensionModel,
		})
		if err != nil {
			t.Fatalf("AnalyticsTelemetry: %v", err)
		}
		if resp.Movers.BaselineMode != BaselineModeUnavailable {
			t.Fatalf("baseline_mode = %q, want unavailable", resp.Movers.BaselineMode)
		}
		if len(resp.Movers.Risers) != 0 || len(resp.Movers.Fallers) != 0 {
			t.Fatalf("movers = %+v, want empty risers and fallers", resp.Movers)
		}
	})
}

func TestQueryTelemetryDimensionBucketsFallbacksAndParity(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	fromMS := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()
	spanMS := 6 * cubeHourMS
	prevStart := fromMS - spanMS

	var events []usage.Event
	seq := 0
	addBatch := func(startMS int64, hours, perHour int, model, clientCategory string) {
		for h := range hours {
			for i := range perHour {
				seq++
				ev := monitoringEvent(
					fmt.Sprintf("fb-%d", seq),
					startMS+int64(h)*cubeHourMS+int64(i)*1000+1000,
					model, "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)),
				)
				ev.Provider = "openai"
				ev.AuthProviderSnapshot = "openai"
				ev.ClientCategory = clientCategory
				events = append(events, ev)
			}
		}
	}

	// codex-cli has a real mover on "mover-codex"; other-client dominates "mover-other".
	addBatch(prevStart, 6, 2, "mover-codex", "codex-cli")
	addBatch(fromMS, 6, 6, "mover-codex", "codex-cli")
	addBatch(prevStart, 6, 2, "mover-other", "other-client")
	addBatch(fromMS, 6, 8, "mover-other", "other-client")

	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, fromMS+spanMS)

	queryBuckets := func(filter usageeventrepo.AnalyticsFilter, useCube bool) ([]usageeventrepo.TelemetryDimensionBucketRow, string) {
		t.Helper()
		tx, err := db.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("BeginTx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		rows, source, err := usageeventrepo.QueryTelemetryDimensionBucketsTx(ctx, tx, filter, TelemetryDimensionModel, useCube)
		if err != nil {
			t.Fatalf("QueryTelemetryDimensionBucketsTx(useCube=%v): %v", useCube, err)
		}
		return rows, source
	}

	alignedFilter := buildFilter(Request{FromMS: prevStart, ToMS: fromMS})
	cubeRows, cubeSource := queryBuckets(alignedFilter, true)
	if cubeSource != "cube" {
		t.Fatalf("aligned ready cube source = %q, want cube", cubeSource)
	}
	rawAlignedRows, rawAlignedSource := queryBuckets(alignedFilter, false)
	if rawAlignedSource != "raw" || !reflect.DeepEqual(cubeRows, rawAlignedRows) {
		t.Fatalf("cube/raw aligned mismatch: source=%q cube=%+v raw=%+v", rawAlignedSource, cubeRows, rawAlignedRows)
	}

	// (a) Non-hour-aligned window falls back to raw and matches explicit raw query.
	unalignedFilter := buildFilter(Request{FromMS: prevStart + 500, ToMS: fromMS - 500})
	unalignedRows, unalignedSource := queryBuckets(unalignedFilter, true)
	if unalignedSource != "raw" {
		t.Fatalf("non-hour-aligned source = %q, want raw", unalignedSource)
	}
	explicitRawUnaligned, _ := queryBuckets(unalignedFilter, false)
	if !reflect.DeepEqual(unalignedRows, explicitRawUnaligned) {
		t.Fatalf("unaligned fallback mismatch: got=%+v want=%+v", unalignedRows, explicitRawUnaligned)
	}

	// (b) Event-only filter falls back to raw and matches raw movers exactly.
	filteredReq := AnalyticsTelemetryRequest{
		FromMS:    fromMS,
		ToMS:      fromMS + spanMS,
		Dimension: TelemetryDimensionModel,
		Filters:   Filters{ClientCategory: "codex-cli"},
	}
	if !hasCubeEventOnlyFilters(buildFilter(Request{Filters: filteredReq.Filters})) {
		t.Fatalf("expected ClientCategory to be treated as an event-only filter")
	}
	filteredResp, err := New(db, false).AnalyticsTelemetry(ctx, filteredReq)
	if err != nil {
		t.Fatalf("AnalyticsTelemetry(event-only filter): %v", err)
	}
	rawFilteredPrev, _ := queryBuckets(buildFilter(Request{FromMS: prevStart, ToMS: fromMS, Filters: filteredReq.Filters}), false)
	wantCurrentDims := map[string]int64{
		"mover-codex": 36,
	}
	wantMovers, err := buildTelemetryMovers(ctx, TelemetryDimensionModel, wantCurrentDims, rawFilteredPrev, cubeGranularityHour, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(filteredResp.Movers, wantMovers) {
		t.Fatalf("event-only filtered movers mismatch:\ngot:  %+v\nwant: %+v", filteredResp.Movers, wantMovers)
	}

	// (c) Stale cube structure_revision falls back to raw and matches cube output.
	if _, err := db.SQLDB().ExecContext(
		ctx,
		`update usage_analytics_cube_state set structure_revision = 'stale-revision' where rollup_name = ?`,
		usageidentity.AnalyticsCubeRollupName,
	); err != nil {
		t.Fatalf("mark cube revision stale: %v", err)
	}
	staleRows, staleSource := queryBuckets(alignedFilter, true)
	if staleSource != "raw" {
		t.Fatalf("stale cube revision source = %q, want raw", staleSource)
	}
	if !reflect.DeepEqual(staleRows, cubeRows) {
		t.Fatalf("stale fallback rows mismatch:\ngot:  %+v\nwant: %+v", staleRows, cubeRows)
	}
}

func TestAnalyticsTelemetryMoversBeyondCardinalityCapNotFabricatedSilent(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	fromMS := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC).UnixMilli()
	spanMS := 2 * cubeHourMS
	prevStart := fromMS - spanMS

	// Create 2,060 distinct models (> telemetryMaxTrackedDimKeys = 2,048).
	// Models 0..2049 each have 1 call in prev and 1 call in curr (not movers).
	// Models 2050..2058 (strictly past the 2,048 reservoir cap) each have 10 calls
	// in prev AND 10 calls in curr — they must NEVER be reported as "silent" fallers.
	// Model "genuinely-silent" has 12 calls in prev and 0 in curr — MUST be the sole faller.
	var events []usage.Event
	seq := 0
	addEvent := func(ts int64, modelName string) {
		seq++
		ev := monitoringEvent(fmt.Sprintf("cap-%d", seq), ts, modelName, "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)))
		ev.Provider = "openai"
		ev.AuthProviderSnapshot = "openai"
		events = append(events, ev)
	}
	for i := range 2050 {
		m := fmt.Sprintf("fill-model-%04d", i)
		addEvent(prevStart+int64(i)*100+1, m)
		addEvent(fromMS+int64(i)*100+1, m)
	}
	for i := 2050; i < 2059; i++ {
		m := fmt.Sprintf("tail-steady-%04d", i)
		for c := range 10 {
			addEvent(prevStart+int64(i)*100+int64(c)*10+1, m)
			addEvent(fromMS+int64(i)*100+int64(c)*10+1, m)
		}
	}
	for c := range 12 {
		addEvent(prevStart+int64(c)*1000+1, "genuinely-silent")
	}
	if _, err := db.UsageEvents.InsertBatch(ctx, events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	resp, err := New(db, false).AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    fromMS,
		ToMS:      fromMS + spanMS,
		Dimension: TelemetryDimensionModel,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}
	if len(resp.ByDimension) > telemetryMaxDimensionRows {
		t.Fatalf("by_dimension len = %d, exceeds cap %d", len(resp.ByDimension), telemetryMaxDimensionRows)
	}
	for _, f := range resp.Movers.Fallers {
		if strings.HasPrefix(f.Key, "tail-steady-") {
			t.Fatalf("steady model past cardinality cap was fabricated as faller: %+v", f)
		}
	}
	if len(resp.Movers.Fallers) != 1 || resp.Movers.Fallers[0].Key != "genuinely-silent" || resp.Movers.Fallers[0].Kind != "silent" {
		t.Fatalf("fallers = %+v, want single genuinely-silent faller", resp.Movers.Fallers)
	}
}

func TestAnalyticsTelemetryMoversSubHourTimezoneKolkata(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	ist, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatalf("load Asia/Kolkata: %v", err)
	}

	// Build a 2-day previous IST window [2026-12-20 00:00 IST, 2026-12-22 00:00 IST)
	// and verify QueryTelemetryDimensionBucketsWithBucketTx with 15-min pre-bucketing
	// places an event at 2026-12-21 18:45 UTC (2026-12-22 00:15 IST) into 2026-12-22 IST
	// rather than 2026-12-21 IST.
	eventTS := time.Date(2026, 12, 21, 18, 45, 0, 0, time.UTC).UnixMilli()
	wantISTDay := time.Date(2026, 12, 22, 0, 0, 0, 0, ist).UnixMilli()
	ev := monitoringEvent("ist-mover-1", eventTS, "gpt-5", "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)))
	ev.Provider = "openai"
	ev.AuthProviderSnapshot = "openai"
	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{ev}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	catchUpMonitoringCube(t, ctx, db, eventTS+cubeHourMS)

	tx, err := db.SQLDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	filter := buildFilter(Request{
		FromMS: time.Date(2026, 12, 21, 0, 0, 0, 0, ist).UnixMilli(),
		ToMS:   time.Date(2026, 12, 23, 0, 0, 0, 0, ist).UnixMilli(),
	})
	rows, source, err := usageeventrepo.QueryTelemetryDimensionBucketsWithBucketTx(
		ctx, tx, filter, TelemetryDimensionModel, false, cubeQuarterHourMS,
	)
	if err != nil {
		t.Fatalf("QueryTelemetryDimensionBucketsWithBucketTx: %v", err)
	}
	if source != "raw" || len(rows) != 1 {
		t.Fatalf("rows = %+v (source=%q), want 1 raw row", rows, source)
	}
	gotISTDay := cubeBucketMS(rows[0].BucketMS, cubeGranularityDay, ist)
	if gotISTDay != wantISTDay {
		t.Fatalf("bucketed IST day = %s, want %s",
			time.UnixMilli(gotISTDay).In(ist).Format(time.RFC3339),
			time.UnixMilli(wantISTDay).In(ist).Format(time.RFC3339))
	}
}

func TestAnalyticsTelemetrySixFailureLanesWrapped429AndVariantSuffix(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	baseMS := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC).UnixMilli()

	insertFail := func(id string, offsetMS int64, status int, code, summary string) {
		sum := sha256.Sum256([]byte(id))
		ts := baseMS + offsetMS
		if _, err := db.SQLDB().ExecContext(ctx, `
			insert into usage_events (
				event_hash, timestamp_ms, timestamp, model, requested_model, resolved_model, response_model,
				provider, auth_provider_snapshot, auth_file_snapshot, endpoint, method, path,
				input_tokens, output_tokens, total_tokens, latency_ms, failed, fail_status_code,
				fail_code, fail_summary, fail_body, created_at_ms
			) values (?, ?, '2026-12-23T12:00:00Z', 'gpt-5', 'gpt-5', 'gpt-5', 'gpt-5',
				'openai', 'openai', 'cred-1.json', 'POST /v1/chat/completions', 'POST', '/v1/chat/completions',
				10, 0, 10, 200, 1, ?, ?, ?, 'SENSITIVE_BODY', ?)
		`, hex.EncodeToString(sum[:]), ts, status, code, summary, ts); err != nil {
			t.Fatalf("insert fail %s: %v", id, err)
		}
	}

	// All 6 mutually-exclusive lanes:
	insertFail("lane-stream-summary", 1000, 500, "", "upstream stream truncated unexpectedly")
	insertFail("lane-cooldown-summary", 2000, 500, "", "credential entered force cooldown")
	insertFail("lane-wrapped-429", 3000, 500, "", "upstream 429: Credits exhausted")
	insertFail("lane-credits-code", 4000, 500, "credits_exhausted", "")
	insertFail("lane-499-status", 5000, 499, "", "")
	insertFail("lane-499-code", 6000, 500, "context_canceled", "")
	insertFail("lane-5xx", 7000, 502, "bad_gateway", "")
	insertFail("lane-other", 8000, 400, "invalid_request", "")

	// Substitution pairs: variant suffix vs real substitution.
	evVariant := monitoringEvent("sub-variant", baseMS+9000, "gemini-4-neon-xhigh", "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)))
	evVariant.Provider = "gemini"
	evVariant.AuthProviderSnapshot = "gemini"
	evVariant.RequestedModel = "gemini-4-neon-xhigh"
	evVariant.ResolvedModel = "gemini-4-neon"
	evVariant.ResponseModel = "gemini-4-neon"

	evRealSub := monitoringEvent("sub-real", baseMS+10000, "claude-sonnet-4-6", "a1", "s1", false, 10, 10, 0, 0, 20, new(int64(100)))
	evRealSub.Provider = "anthropic"
	evRealSub.AuthProviderSnapshot = "anthropic"
	evRealSub.RequestedModel = "claude-sonnet-4-6"
	evRealSub.ResolvedModel = "claude-sonnet-4-6"
	evRealSub.ResponseModel = "claude-sonnet-4-5-20250929"

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{evVariant, evRealSub}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	resp, err := New(db, false).AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:    baseMS,
		ToMS:      baseMS + cubeHourMS,
		Dimension: TelemetryDimensionModel,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}
	if len(resp.Buckets) != 1 {
		t.Fatalf("buckets len = %d, want 1", len(resp.Buckets))
	}
	b := resp.Buckets[0]
	if b.StreamTruncated != 1 || b.ForceCooldown != 1 || b.RateLimit429 != 2 ||
		b.ClientCanceled499 != 2 || b.Upstream5xx != 1 || b.OtherFailed != 1 {
		t.Fatalf("6 failure lanes = %+v, want stream=1 cooldown=1 rl429=2 cancel499=2 5xx=1 other=1", b)
	}
	sumLanes := b.StreamTruncated + b.ForceCooldown + b.RateLimit429 + b.ClientCanceled499 + b.Upstream5xx + b.OtherFailed
	if sumLanes != b.FailedCalls || b.FailedCalls != 8 {
		t.Fatalf("lane sum = %d, failed_calls = %d, want 8", sumLanes, b.FailedCalls)
	}

	var sawVariant, sawReal bool
	for _, pair := range resp.SubstitutionPairs {
		if pair.RequestedModel == "gemini-4-neon-xhigh" && pair.ResponseModel == "gemini-4-neon" {
			sawVariant = true
			if !pair.IsVariantSuffix || !pair.MatchesResolved {
				t.Fatalf("variant pair = %+v, want IsVariantSuffix=true MatchesResolved=true", pair)
			}
		}
		if pair.RequestedModel == "claude-sonnet-4-6" && pair.ResponseModel == "claude-sonnet-4-5-20250929" {
			sawReal = true
			if pair.IsVariantSuffix || pair.MatchesResolved {
				t.Fatalf("real substitution pair = %+v, want IsVariantSuffix=false MatchesResolved=false", pair)
			}
		}
	}
	if !sawVariant || !sawReal {
		t.Fatalf("substitution_pairs missing expected pairs: %+v", resp.SubstitutionPairs)
	}
}

func TestIsModelVariantSuffixPair(t *testing.T) {
	cases := []struct {
		req  string
		resp string
		want bool
	}{
		{"gemini-4-neon-xhigh", "gemini-4-neon", true},
		{"Gemini-4-Neon-High", "gemini-4-neon", true},
		{"gpt-5.4-thinking-high", "gpt-5.4", true},
		{"gpt-5.4-thinking-high", "gpt-5.4-thinking", true},
		{"claude-opus-4-6:max", "claude-opus-4-6", true},
		{"gpt-5.4-fast", "gpt-5.4", true},
		{"gemini-4-carbon-any", "gemini-4-carbon", true},
		{"claude-sonnet-4-6", "claude-sonnet-4-5-20250929", false},
		{"gemini-4-neon", "gemini-4-neon", false},
		{"gemini-4-neon-xhigh", "claude-opus-4-6", false},
		{"gemini-4-neon-high-fast-any", "gemini-4-neon", false},
	}
	for _, tc := range cases {
		if got := isModelVariantSuffixPair(tc.req, tc.resp); got != tc.want {
			t.Fatalf("isModelVariantSuffixPair(%q, %q) = %v, want %v", tc.req, tc.resp, got, tc.want)
		}
	}
}

func TestAnalyticsTelemetryMoversZScoreNullAndRankingOrder(t *testing.T) {
	baseMS := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC).UnixMilli()
	prevRows := []usageeventrepo.TelemetryDimensionBucketRow{
		{BucketMS: baseMS, Key: "est-high-z", Calls: 10},
		{BucketMS: baseMS, Key: "est-mod-z", Calls: 100},
		{BucketMS: baseMS, Key: "silent-model", Calls: 25},
	}
	currentDims := map[string]int64{
		"est-high-z": 40,  // prev=10, delta=+30, z=+30/sqrt(10) ~= 9.49
		"est-mod-z":  130, // prev=100, delta=+30, z=+30/10 = 3.0
		"new-big":    500, // prev=0, curr=500 -> kind=new, ZScore=nil, must sort AFTER established risers
		"new-mid":    50,  // prev=0, curr=50 -> kind=new, after new-big
		"new-below":  9,   // prev=0, curr=9 < 10 -> excluded
	}
	movers, err := buildTelemetryMovers(t.Context(), TelemetryDimensionModel, currentDims, prevRows, cubeGranularityHour, time.UTC)
	if err != nil {
		t.Fatal(err)
	}

	wantOrder := []string{"est-high-z", "est-mod-z", "new-big", "new-mid"}
	if len(movers.Risers) != len(wantOrder) {
		t.Fatalf("risers = %+v, want %v", movers.Risers, wantOrder)
	}
	for i, wantKey := range wantOrder {
		got := movers.Risers[i]
		if got.Key != wantKey {
			t.Fatalf("risers[%d].Key = %q, want %q (all=%+v)", i, got.Key, wantKey, movers.Risers)
		}
		if got.Kind == "new" {
			if got.ZScore != nil {
				t.Fatalf("new mover %q has non-nil ZScore: %v", got.Key, *got.ZScore)
			}
		} else {
			if got.ZScore == nil {
				t.Fatalf("established mover %q has nil ZScore", got.Key)
			}
		}
	}
	if len(movers.Fallers) != 1 || movers.Fallers[0].Key != "silent-model" || movers.Fallers[0].ZScore == nil {
		t.Fatalf("fallers = %+v, want silent-model with non-nil ZScore", movers.Fallers)
	}

	// Verify JSON serialization emits explicit null for new mover z_score.
	raw, err := json.Marshal(movers.Risers[2])
	if err != nil {
		t.Fatalf("marshal new mover: %v", err)
	}
	if !strings.Contains(string(raw), `"z_score":null`) {
		t.Fatalf("new mover JSON = %s, want explicit z_score:null", string(raw))
	}
}

func TestAnalyticsTelemetryDistinctDimensionLimit(t *testing.T) {
	ctx := t.Context()
	fromMS := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()
	for _, window := range []string{"current", "previous"} {
		t.Run(window, func(t *testing.T) {
			db := newMonitoringTestStore(t)
			ts := fromMS
			if window == "previous" {
				ts -= cubeHourMS
			}
			if _, err := db.SQLDB().ExecContext(ctx, `
				with recursive seq(i) as (select 1 union all select i+1 from seq where i < ?)
				insert into usage_events (event_hash, timestamp_ms, timestamp, model, endpoint, created_at_ms)
				select printf('%064x', i), ?, '2026-12-20T12:00:00Z', 'key-' || i, '-', ? from seq
			`, maxTelemetryDistinctDimensions+1, ts, ts); err != nil {
				t.Fatal(err)
			}
			resp, err := New(db, false).AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{FromMS: fromMS, ToMS: fromMS + cubeHourMS})
			if resp != nil || !errors.Is(err, ErrAnalyticsQueryLimitExceeded) {
				t.Fatalf("over-cap %s window: response present = %v, error = %v", window, resp != nil, err)
			}
		})
	}
}

func TestAnalyticsTelemetryWrappedCode429LaneAndFullEmailRedaction(t *testing.T) {
	ctx := t.Context()
	db := newMonitoringTestStore(t)
	fromMS := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli()

	// Persist a normally ingested fail_summary (pre-masked by usage.FailSummaryFromBody to "o***@secret-corp.example")
	// as well as verifying raw unmasked email + URL handling.
	persistedSummary := usage.FailSummaryFromBody("contact ops@secret-corp.example via https://internal.corp.local/v1")
	if !strings.Contains(persistedSummary, "***@secret-corp.example") {
		t.Fatalf("expected persisted summary to contain pre-masked email form, got %q", persistedSummary)
	}

	if _, err := db.SQLDB().ExecContext(ctx, `
		insert into usage_events (
			event_hash, timestamp_ms, timestamp, model, endpoint,
			failed, fail_status_code, fail_code, fail_summary, created_at_ms
		) values (
			printf('%064x', 1), ?, '2026-12-20T12:00:00Z', 'gpt-4o', '-',
			1, 500, 'code_429', ?, ?
		)
	`, fromMS+1000, persistedSummary, fromMS+1000); err != nil {
		t.Fatal(err)
	}

	resp, err := New(db, false).AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS: fromMS,
		ToMS:   fromMS + cubeHourMS,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry failed: %v", err)
	}
	if len(resp.Buckets) != 1 || resp.Buckets[0].RateLimit429 != 1 || resp.Buckets[0].Upstream5xx != 0 {
		t.Fatalf("buckets = %+v, want RateLimit429=1 Upstream5xx=0 for outer-500 code_429", resp.Buckets)
	}
	if len(resp.FailureGroups) != 1 {
		t.Fatalf("failure_groups = %+v, want 1", resp.FailureGroups)
	}
	gotSummary := resp.FailureGroups[0].SampleSummary
	if strings.Contains(gotSummary, "secret-corp.example") || strings.Contains(gotSummary, "internal.corp.local") {
		t.Fatalf("sample_summary leaked email domain or URL: %q", gotSummary)
	}
	if !strings.Contains(gotSummary, "[redacted-email]") {
		t.Fatalf("sample_summary = %q, want [redacted-email]", gotSummary)
	}

	// Direct raw unmasked email and URL are both fully redacted.
	rawOut := sanitizeTelemetryFailSummary("notify admin@corp.internal via https://internal.corp.local/v1")
	if strings.Contains(rawOut, "corp.internal") || strings.Contains(rawOut, "internal.corp.local") ||
		!strings.Contains(rawOut, "[redacted-email]") || !strings.Contains(rawOut, "[redacted-url]") {
		t.Fatalf("sanitizeTelemetryFailSummary(raw) = %q, want full email and URL redaction", rawOut)
	}
}

func TestAnalyticsTelemetrySeparateReasoningParityWithCubeOnAliasContext(t *testing.T) {
	ctx := context.Background()
	db := newMonitoringTestStore(t)
	baseMS := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()

	// 1. Custom alias identified strictly via auth_type='aistudio' (provider & snapshot & executor empty).
	//    output=60, reasoning=40 -> effective output=100, decode=2000ms -> TPS=50.
	e1 := monitoringEvent("tps-alias-auth", baseMS+1000, "custom-thinking-alias", "a1", "s1", false, 50, 60, 40, 0, 150, new(int64(2500)))
	e1.Provider = ""
	e1.AuthProviderSnapshot = ""
	e1.ExecutorType = ""
	e1.AuthType = "aistudio"
	e1.TTFTMS = new(int64(500))
	e1.Stream = new(true)

	// 2. Custom alias isolating RawProvider='gemini' behind non-gemini auth_provider_snapshot='custom-relay'
	//    (executor_type and auth_type empty). output=30, reasoning=20 -> effective output=50, decode=1000ms -> TPS=50.
	e2 := monitoringEvent("tps-alias-raw-provider", baseMS+2000, "custom-thinking-alias", "a2", "s2", false, 50, 30, 20, 0, 100, new(int64(1200)))
	e2.Provider = "gemini"
	e2.AuthProviderSnapshot = "custom-relay"
	e2.ExecutorType = ""
	e2.AuthType = ""
	e2.TTFTMS = new(int64(200))
	e2.Stream = new(true)

	// 3. Custom alias isolating ExecutorType='gemini' behind non-gemini auth_provider_snapshot='custom-relay'
	//    (provider and auth_type empty). output=30, reasoning=20 -> effective output=50, decode=1000ms -> TPS=50.
	e3 := monitoringEvent("tps-alias-executor", baseMS+3000, "custom-thinking-alias", "a3", "s3", false, 50, 30, 20, 0, 100, new(int64(1200)))
	e3.Provider = ""
	e3.AuthProviderSnapshot = "custom-relay"
	e3.ExecutorType = "gemini"
	e3.AuthType = ""
	e3.TTFTMS = new(int64(200))
	e3.Stream = new(true)

	if _, err := db.UsageEvents.InsertBatch(ctx, []usage.Event{e1, e2, e3}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	svc := New(db, false)
	telResp, err := svc.AnalyticsTelemetry(ctx, AnalyticsTelemetryRequest{
		FromMS:  baseMS,
		ToMS:    baseMS + cubeHourMS,
		TPSMode: TelemetryTPSModeExcludeTTFT,
	})
	if err != nil {
		t.Fatalf("AnalyticsTelemetry: %v", err)
	}
	if telResp.Summary.TPS.Samples != 3 {
		t.Fatalf("telemetry samples = %d, want 3", telResp.Summary.TPS.Samples)
	}
	if telResp.Summary.TPS.Avg == nil || math.Abs(*telResp.Summary.TPS.Avg-50.0) > 1e-9 {
		t.Fatalf("telemetry exclude_ttft avg = %v, want 50.0 (matching cube separate reasoning)", telResp.Summary.TPS.Avg)
	}
	// Verify auth_provider_snapshot='custom-relay' remains the provider dimension grouping key.
	customRelayCount := 0
	for _, pt := range telResp.Scatter {
		if pt.Provider == "custom-relay" {
			customRelayCount++
		}
	}
	if customRelayCount != 2 {
		t.Fatalf("scatter custom-relay provider count = %d, want 2 (snapshot grouping preserved)", customRelayCount)
	}

	includeComp := false
	cubeResp, err := svc.AnalyticsCube(ctx, AnalyticsCubeRequest{
		FromMS:            baseMS,
		ToMS:              baseMS + cubeHourMS,
		Timezone:          "UTC",
		Granularity:       "hour",
		IncludeComparison: &includeComp,
	})
	if err != nil {
		t.Fatalf("AnalyticsCube: %v", err)
	}
	sumCube := sumCubeRows(t, cubeResp.Rows)
	// Cube stream_output_tokens (col 22) = (60+40) + (30+20) + (30+20) = 200, decode_ms (col 23) = 4000 -> 50 tok/s.
	if sumCube[22] != 200 || sumCube[23] != 4000 {
		t.Fatalf("cube stream = (out=%.0f, decode_ms=%.0f), want (200, 4000)", sumCube[22], sumCube[23])
	}
}
