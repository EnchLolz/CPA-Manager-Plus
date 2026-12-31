//go:build unix

package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackfillWireRowRoundTripPreservesAllFields(t *testing.T) {
	full := HistoricalBackfillRow{
		ID:                      42,
		RequestID:               sql.NullString{String: "req-42", Valid: true},
		EventHash:               "hash-42",
		TimestampMS:             1700000000123,
		Timestamp:               "2023-11-14T22:13:20.123Z",
		Provider:                sql.NullString{String: "openai", Valid: true},
		ExecutorType:            sql.NullString{String: "codex", Valid: true},
		Model:                   "gpt-5",
		Endpoint:                sql.NullString{String: "/v1/responses", Valid: true},
		Method:                  sql.NullString{String: "POST", Valid: true},
		Path:                    sql.NullString{String: "/v1/responses", Valid: true},
		ClientIP:                sql.NullString{String: "127.0.0.1", Valid: true},
		XForwardedFor:           sql.NullString{String: "10.0.0.1", Valid: true},
		UserAgent:               sql.NullString{String: "agent/1.0", Valid: true},
		AuthType:                sql.NullString{String: "oauth", Valid: true},
		AuthIndex:               sql.NullString{String: "idx-1", Valid: true},
		Source:                  sql.NullString{String: "src", Valid: true},
		SourceHash:              sql.NullString{String: "shash", Valid: true},
		APIKeyHash:              sql.NullString{String: "khash", Valid: true},
		AccountSnapshot:         sql.NullString{String: "acct", Valid: true},
		AuthLabelSnapshot:       sql.NullString{String: "label", Valid: true},
		AuthFileSnapshot:        sql.NullString{String: "auth.json", Valid: true},
		AuthProviderSnapshot:    sql.NullString{String: "openai", Valid: true},
		AuthAccountIDSnapshot:   sql.NullString{String: "acct-id", Valid: true},
		AuthProjectIDSnapshot:   sql.NullString{String: "proj-id", Valid: true},
		AuthSnapshotAtMS:        sql.NullInt64{Int64: 1700000000000, Valid: true},
		RequestedModel:          sql.NullString{String: "gpt-5", Valid: true},
		ResolvedModel:           sql.NullString{String: "gpt-5-2026", Valid: true},
		ReasoningEffort:         sql.NullString{String: "high", Valid: true},
		ServiceTier:             sql.NullString{String: "priority", Valid: true},
		RequestServiceTier:      sql.NullString{String: "priority", Valid: true},
		ResponseServiceTier:     sql.NullString{String: "priority", Valid: true},
		CacheInputMode:          sql.NullString{String: "inclusive", Valid: true},
		InputTokens:             100,
		OutputTokens:            50,
		ReasoningTokens:         25,
		CachedTokens:            10,
		CacheTokens:             10,
		CacheReadTokens:         10,
		CacheCreationTokens:     5,
		NormalizedUncachedInput: sql.NullInt64{Int64: 90, Valid: true},
		NormalizedTotalInput:    sql.NullInt64{Int64: 100, Valid: true},
		NormalizedCacheRead:     sql.NullInt64{Int64: 10, Valid: true},
		NormalizedCacheCreation: sql.NullInt64{Int64: 5, Valid: true},
		TotalTokens:             175,
		LatencyMS:               sql.NullInt64{Int64: 320, Valid: true},
		TTFTMS:                  sql.NullInt64{Int64: 80, Valid: true},
		Failed:                  1,
		FailStatusCode:          sql.NullInt64{Int64: 429, Valid: true},
		FailSummary:             sql.NullString{String: "rate limited", Valid: true},
		ResponseMetadataJSON:    sql.NullString{String: `{"trace":"t1"}`, Valid: true},
		HeaderQuotaRecoverAtMS:  sql.NullInt64{Int64: 1700000060000, Valid: true},
		HeaderQuotaUsedPercent:  sql.NullFloat64{Float64: 82.5, Valid: true},
		HeaderQuotaPlanType:     sql.NullString{String: "pro", Valid: true},
		HeaderErrorKind:         sql.NullString{String: "quota", Valid: true},
		HeaderErrorCode:         sql.NullString{String: "rate_limit", Valid: true},
		HeaderTraceID:           sql.NullString{String: "trace-123", Valid: true},
		FailBody:                sql.NullString{String: "too many requests", Valid: true},
		RawJSON:                 sql.NullString{String: `{"ok":false}`, Valid: true},
		ResponseModel:           sql.NullString{String: "gpt-5-2026", Valid: true},
		SessionID:               sql.NullString{String: "sess-1", Valid: true},
		ParentSessionID:         sql.NullString{String: "parent-1", Valid: true},
		AccessTokenSHA256:       sql.NullString{String: "tokhash", Valid: true},
		Generate:                sql.NullInt64{Int64: 1, Valid: true},
		Stream:                  sql.NullInt64{Int64: 0, Valid: true},
		CreatedAtMS:             1700000000500,
	}

	raw, err := json.Marshal(EncodeHistoricalBackfillRow(full))
	if err != nil {
		t.Fatalf("marshal wire row: %v", err)
	}
	var wire BackfillWireRow
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal wire row: %v", err)
	}
	got := DecodeHistoricalBackfillRow(wire)
	if !reflect.DeepEqual(got, full) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, full)
	}

	// Verify NULLs stay invalid and zero-value Valid fields stay valid.
	sparse := HistoricalBackfillRow{
		ID:          7,
		EventHash:   "hash-7",
		TimestampMS: 1700000000000,
		Timestamp:   "2023-11-14T22:13:20Z",
		Model:       "m",
		LatencyMS:   sql.NullInt64{Int64: 0, Valid: true},
		Provider:    sql.NullString{String: "", Valid: true},
	}
	rawSparse, err := json.Marshal(EncodeHistoricalBackfillRow(sparse))
	if err != nil {
		t.Fatalf("marshal sparse wire row: %v", err)
	}
	var wireSparse BackfillWireRow
	if err := json.Unmarshal(rawSparse, &wireSparse); err != nil {
		t.Fatalf("unmarshal sparse wire row: %v", err)
	}
	gotSparse := DecodeHistoricalBackfillRow(wireSparse)
	if !reflect.DeepEqual(gotSparse, sparse) {
		t.Fatalf("sparse round-trip mismatch:\ngot:  %+v\nwant: %+v", gotSparse, sparse)
	}
}

func startTestUnixHTTPServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	sockDir, err := os.MkdirTemp("/tmp", "cpamp-bfsock-*")
	if err != nil {
		t.Fatalf("create socket temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "reader.sock")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %s: %v", sockPath, err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return sockPath
}

func TestSocketReadOnlyBackfillSourceMapsErrorCodesAndRedactsSocketPath(t *testing.T) {
	t.Run("absent socket maps to ErrBackfillSourceUnavailable and redacts path", func(t *testing.T) {
		missingSock := filepath.Join(t.TempDir(), "nonexistent", "reader.sock")
		src := NewSocketReadOnlyBackfillSource(missingSock)
		err := src.Open(context.Background(), strings.Repeat("a", 64))
		if !errors.Is(err, ErrBackfillSourceUnavailable) {
			t.Fatalf("Open error = %v, want ErrBackfillSourceUnavailable", err)
		}
		if strings.Contains(err.Error(), missingSock) {
			t.Fatalf("error leaked socket path %q: %v", missingSock, err)
		}
	})

	cases := []struct {
		name       string
		status     int
		code       string
		message    string
		wantTarget error
	}{
		{
			name:       "source_unavailable",
			status:     http.StatusServiceUnavailable,
			code:       BackfillReaderCodeSourceUnavailable,
			message:    "missing /secret/host/usage.sqlite",
			wantTarget: ErrBackfillSourceUnavailable,
		},
		{
			name:       "source_sidecar_present",
			status:     http.StatusServiceUnavailable,
			code:       BackfillReaderCodeSourceSidecarPresent,
			message:    "non-empty -wal at /secret/host/usage.sqlite-wal",
			wantTarget: ErrBackfillSourceSidecarPresent,
		},
		{
			name:       "source_changed",
			status:     http.StatusConflict,
			code:       BackfillReaderCodeSourceChanged,
			message:    "digest drift at /secret/host/usage.sqlite",
			wantTarget: ErrBackfillSourceChanged,
		},
		{
			name:       "row_too_large",
			status:     http.StatusRequestEntityTooLarge,
			code:       BackfillReaderCodeRowTooLarge,
			message:    "row exceeds limit at /secret/host/usage.sqlite",
			wantTarget: ErrBackfillRowTooLarge,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sockPath string
			sockPath = startTestUnixHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(BackfillReaderErrorResponse{
					Code:  tc.code,
					Error: tc.message + " via " + sockPath,
				})
			}))
			src := NewSocketReadOnlyBackfillSource(sockPath)
			err := src.VerifyFinalIntegrity(context.Background(), strings.Repeat("a", 64))
			if !errors.Is(err, tc.wantTarget) {
				t.Fatalf("VerifyFinalIntegrity error = %v, want %v", err, tc.wantTarget)
			}
			if strings.Contains(err.Error(), sockPath) || strings.Contains(err.Error(), "/secret/host/") {
				t.Fatalf("error leaked host or socket path: %v", err)
			}
		})
	}
}

func TestSocketReadOnlyBackfillSourceOperationsAndRetire(t *testing.T) {
	var closeCalls atomic.Int32
	var retireCalls atomic.Int32

	sockPath := startTestUnixHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case BackfillReaderOpenPath:
			_ = json.NewEncoder(w).Encode(BackfillReaderOKResponse{OK: true})
		case BackfillReaderReadBatchPath:
			_ = json.NewEncoder(w).Encode(BackfillReaderReadBatchResponse{
				Rows: []BackfillWireRow{
					EncodeHistoricalBackfillRow(HistoricalBackfillRow{
						ID:          1,
						EventHash:   "ev-1",
						TimestampMS: 1700000000000,
						Timestamp:   "2023-11-14T22:13:20Z",
						Model:       "gpt-5",
						TotalTokens: 10,
						CreatedAtMS: 1700000000000,
					}),
				},
			})
		case BackfillReaderReadColdDaySummariesPath:
			_ = json.NewEncoder(w).Encode(BackfillReaderReadColdDaySummariesResponse{
				Summaries: map[string]HistoricalColdDaySummary{
					"2023-11-14": {Day: "2023-11-14", Count: 1, TotalTokens: 10},
				},
			})
		case BackfillReaderReadColdHashBatchPath:
			_ = json.NewEncoder(w).Encode(BackfillReaderReadColdHashBatchResponse{
				Rows: []HistoricalColdHashRow{{ID: 1, EventHash: "ev-1"}},
			})
		case BackfillReaderVerifyFinalIntegrityPath:
			_ = json.NewEncoder(w).Encode(BackfillReaderOKResponse{OK: true})
		case BackfillReaderClosePath:
			closeCalls.Add(1)
			_ = json.NewEncoder(w).Encode(BackfillReaderOKResponse{OK: true})
		case BackfillReaderRetirePath:
			retireCalls.Add(1)
			_ = json.NewEncoder(w).Encode(BackfillReaderRetireResponse{Retired: true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	src := NewSocketReadOnlyBackfillSource(sockPath)
	ctx := context.Background()
	if err := src.Open(ctx, strings.Repeat("b", 64)); err != nil {
		t.Fatalf("Open: %v", err)
	}
	rows, err := src.ReadBatch(ctx, 0, 10, 1800000000000, 100)
	if err != nil || len(rows) != 1 || rows[0].EventHash != "ev-1" {
		t.Fatalf("ReadBatch = (%+v, %v), want 1 row ev-1", rows, err)
	}
	summaries, err := src.ReadColdDaySummaries(ctx, 10, 1800000000000)
	if err != nil || summaries["2023-11-14"].Count != 1 {
		t.Fatalf("ReadColdDaySummaries = (%+v, %v)", summaries, err)
	}
	hashes, err := src.ReadColdHashBatch(ctx, 0, 10, 1800000000000, 100)
	if err != nil || len(hashes) != 1 || hashes[0].EventHash != "ev-1" {
		t.Fatalf("ReadColdHashBatch = (%+v, %v)", hashes, err)
	}
	if err := src.VerifyFinalIntegrity(ctx, strings.Repeat("b", 64)); err != nil {
		t.Fatalf("VerifyFinalIntegrity: %v", err)
	}
	if err := src.Retire(ctx); err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close after Retire: %v", err)
	}
	if retireCalls.Load() != 1 {
		t.Fatalf("retireCalls = %d, want 1", retireCalls.Load())
	}
	if closeCalls.Load() != 0 {
		t.Fatalf("closeCalls after Retire = %d, want 0", closeCalls.Load())
	}
}

func TestSocketReadOnlyBackfillSourceDeadlinesAlignedAndRespectCallerCtx(t *testing.T) {
	if backfillSocketFullDBTimeout != 10*time.Minute {
		t.Fatalf("backfillSocketFullDBTimeout = %s, want 10m", backfillSocketFullDBTimeout)
	}
	if backfillSocketBatchTimeout != 2*time.Minute {
		t.Fatalf("backfillSocketBatchTimeout = %s, want 2m", backfillSocketBatchTimeout)
	}
	if backfillSocketControlTimeout != 15*time.Second {
		t.Fatalf("backfillSocketControlTimeout = %s, want 15s", backfillSocketControlTimeout)
	}

	sockPath := startTestUnixHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))

	src := NewSocketReadOnlyBackfillSource(sockPath)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := src.ReadColdDaySummaries(ctx, 10, 1800000000000)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ReadColdDaySummaries with short caller deadline = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > time.Second {
		t.Fatalf("ReadColdDaySummaries took %s despite 60ms caller deadline", elapsed)
	}
}
