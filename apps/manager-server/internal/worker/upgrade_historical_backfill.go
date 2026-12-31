package worker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/sqliteutil"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	defaultHistoricalBackfillBatchSize            = 500
	defaultHistoricalBackfillBatchInterval        = 150 * time.Millisecond
	defaultHistoricalBackfillPauseRetryInterval   = 60 * time.Second
	defaultHistoricalBackfillInitialDelay         = 25 * time.Second
	defaultHistoricalBackfillWakeDebounceInterval = 5 * time.Second
	defaultHistoricalBackfillWakeEveryNBatches    = 10
	defaultHistoricalBackfillMaxBatchesPerBurst   = 10

	historicalBackfillBusyMaxAttempts = 5
	historicalBackfillVerifyBatchSize = 5000
	historicalBackfillLedgerChunkSize = 500
	historicalBackfillHashChunkBytes  = 1024 * 1024
)

var (
	// ErrBackfillSourceUnavailable reports that the preserved source database is
	// missing, not a regular file, symlinked, or resolves inside the active target
	// data directory.
	ErrBackfillSourceUnavailable = errors.New("historical backfill source unavailable")
	// ErrBackfillSourceSidecarPresent reports that a non-empty SQLite WAL or
	// rollback journal sidecar is currently alongside the source database.
	ErrBackfillSourceSidecarPresent = errors.New("historical backfill source sidecar present")
	// ErrBackfillSourceChanged reports that the preserved source database
	// drifted from the verified digest or regular-file identity.
	ErrBackfillSourceChanged = errors.New("historical backfill source changed")
	// ErrBackfillRowTooLarge reports that a single historical usage_events row
	// exceeds the maximum backfill transport response size.
	ErrBackfillRowTooLarge = errors.New("historical backfill source row exceeds response size limit")
)

// HistoricalBackfillRow holds one raw usage_events row read from the preserved
// historical source database.
type HistoricalBackfillRow struct {
	ID                      int64
	RequestID               sql.NullString
	EventHash               string
	TimestampMS             int64
	Timestamp               string
	Provider                sql.NullString
	ExecutorType            sql.NullString
	Model                   string
	Endpoint                sql.NullString
	Method                  sql.NullString
	Path                    sql.NullString
	ClientIP                sql.NullString
	XForwardedFor           sql.NullString
	UserAgent               sql.NullString
	AuthType                sql.NullString
	AuthIndex               sql.NullString
	Source                  sql.NullString
	SourceHash              sql.NullString
	APIKeyHash              sql.NullString
	AccountSnapshot         sql.NullString
	AuthLabelSnapshot       sql.NullString
	AuthFileSnapshot        sql.NullString
	AuthProviderSnapshot    sql.NullString
	AuthAccountIDSnapshot   sql.NullString
	AuthProjectIDSnapshot   sql.NullString
	AuthSnapshotAtMS        sql.NullInt64
	RequestedModel          sql.NullString
	ResolvedModel           sql.NullString
	ReasoningEffort         sql.NullString
	ServiceTier             sql.NullString
	RequestServiceTier      sql.NullString
	ResponseServiceTier     sql.NullString
	CacheInputMode          sql.NullString
	InputTokens             int64
	OutputTokens            int64
	ReasoningTokens         int64
	CachedTokens            int64
	CacheTokens             int64
	CacheReadTokens         int64
	CacheCreationTokens     int64
	NormalizedUncachedInput sql.NullInt64
	NormalizedTotalInput    sql.NullInt64
	NormalizedCacheRead     sql.NullInt64
	NormalizedCacheCreation sql.NullInt64
	TotalTokens             int64
	LatencyMS               sql.NullInt64
	TTFTMS                  sql.NullInt64
	Failed                  int64
	FailStatusCode          sql.NullInt64
	FailSummary             sql.NullString
	ResponseMetadataJSON    sql.NullString
	HeaderQuotaRecoverAtMS  sql.NullInt64
	HeaderQuotaUsedPercent  sql.NullFloat64
	HeaderQuotaPlanType     sql.NullString
	HeaderErrorKind         sql.NullString
	HeaderErrorCode         sql.NullString
	HeaderTraceID           sql.NullString
	FailBody                sql.NullString
	RawJSON                 sql.NullString
	ResponseModel           sql.NullString
	SessionID               sql.NullString
	ParentSessionID         sql.NullString
	AccessTokenSHA256       sql.NullString
	Generate                sql.NullInt64
	Stream                  sql.NullInt64
	CreatedAtMS             int64
}

// HistoricalColdDaySummary aggregates cold-window event counts and token sums
// grouped by UTC day (YYYY-MM-DD).
type HistoricalColdDaySummary struct {
	Day             string `json:"day"`
	Count           int64  `json:"count"`
	InputTokens     int64  `json:"inputTokens"`
	OutputTokens    int64  `json:"outputTokens"`
	ReasoningTokens int64  `json:"reasoningTokens"`
	TotalTokens     int64  `json:"totalTokens"`
}

// HistoricalBackfillSource abstracts reading frozen historical usage_events
// batches and integrity checks from either a local read-only SQLite file or an
// out-of-process transport.
type HistoricalBackfillSource interface {
	Open(ctx context.Context, expectedSHA256 string) error
	ReadBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]HistoricalBackfillRow, error)
	ReadColdDaySummaries(ctx context.Context, maxID, beforeTimestampMS int64) (map[string]HistoricalColdDaySummary, error)
	VerifyFinalIntegrity(ctx context.Context, expectedSHA256 string) error
	Close() error
}

// HistoricalColdHashRow holds the minimal (id, event_hash) projection used
// during cold-window verification.
type HistoricalColdHashRow struct {
	ID        int64  `json:"id"`
	EventHash string `json:"eventHash"`
}

type historicalColdHashRow = HistoricalColdHashRow

type historicalColdHashReader interface {
	ReadColdHashBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]HistoricalColdHashRow, error)
}

type historicalBackfillRetirer interface {
	Retire(ctx context.Context) error
}

type sourceColumnSpec struct {
	name     string
	fallback string
	expr     func(col string) string
}

var usageEventsSelectColumns = []sourceColumnSpec{
	{name: "id", fallback: "0"},
	{name: "request_id", fallback: "NULL"},
	{name: "event_hash", fallback: "''", expr: func(c string) string { return "coalesce(" + c + ", '')" }},
	{name: "timestamp_ms", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "timestamp", fallback: "''", expr: func(c string) string { return "coalesce(" + c + ", '')" }},
	{name: "provider", fallback: "NULL"},
	{name: "executor_type", fallback: "NULL"},
	{name: "model", fallback: "''", expr: func(c string) string { return "coalesce(" + c + ", '')" }},
	{name: "endpoint", fallback: "NULL"},
	{name: "method", fallback: "NULL"},
	{name: "path", fallback: "NULL"},
	{name: "client_ip", fallback: "NULL"},
	{name: "x_forwarded_for", fallback: "NULL"},
	{name: "user_agent", fallback: "NULL"},
	{name: "auth_type", fallback: "NULL"},
	{name: "auth_index", fallback: "NULL"},
	{name: "source", fallback: "NULL"},
	{name: "source_hash", fallback: "NULL"},
	{name: "api_key_hash", fallback: "NULL"},
	{name: "account_snapshot", fallback: "NULL"},
	{name: "auth_label_snapshot", fallback: "NULL"},
	{name: "auth_file_snapshot", fallback: "NULL"},
	{name: "auth_provider_snapshot", fallback: "NULL"},
	{name: "auth_account_id_snapshot", fallback: "NULL"},
	{name: "auth_project_id_snapshot", fallback: "NULL"},
	{name: "auth_snapshot_at_ms", fallback: "NULL"},
	{name: "requested_model", fallback: "NULL"},
	{name: "resolved_model", fallback: "NULL"},
	{name: "reasoning_effort", fallback: "NULL"},
	{name: "service_tier", fallback: "NULL"},
	{name: "request_service_tier", fallback: "NULL"},
	{name: "response_service_tier", fallback: "NULL"},
	{name: "cache_input_mode", fallback: "NULL"},
	{name: "input_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "output_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "reasoning_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "cached_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "cache_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "cache_read_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "cache_creation_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "normalized_uncached_input_tokens", fallback: "NULL"},
	{name: "normalized_total_input_tokens", fallback: "NULL"},
	{name: "normalized_cache_read_tokens", fallback: "NULL"},
	{name: "normalized_cache_creation_tokens", fallback: "NULL"},
	{name: "total_tokens", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "latency_ms", fallback: "NULL"},
	{name: "ttft_ms", fallback: "NULL"},
	{name: "failed", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", 0)" }},
	{name: "fail_status_code", fallback: "NULL"},
	{name: "fail_summary", fallback: "NULL"},
	{name: "response_metadata_json", fallback: "NULL"},
	{name: "header_quota_recover_at_ms", fallback: "NULL"},
	{name: "header_quota_used_percent", fallback: "NULL"},
	{name: "header_quota_plan_type", fallback: "NULL"},
	{name: "header_error_kind", fallback: "NULL"},
	{name: "header_error_code", fallback: "NULL"},
	{name: "header_trace_id", fallback: "NULL"},
	{name: "fail_body", fallback: "NULL"},
	{name: "raw_json", fallback: "NULL"},
	{name: "response_model", fallback: "NULL"},
	{name: "session_id", fallback: "NULL"},
	{name: "parent_session_id", fallback: "NULL"},
	{name: "access_token_sha256", fallback: "NULL"},
	{name: "generate", fallback: "NULL"},
	{name: "stream", fallback: "NULL"},
	{name: "created_at_ms", fallback: "0", expr: func(c string) string { return "coalesce(" + c + ", timestamp_ms, 0)" }},
}

// LocalReadOnlyBackfillSource reads frozen historical usage_events directly
// from a local read-only SQLite file while enforcing digest, regular-file,
// target-directory exclusion, and file-drift invariants around every read.
type LocalReadOnlyBackfillSource struct {
	sourceDBPath       string
	forbiddenTargetDir string
	allowedSourceRoot  string

	mu              sync.Mutex
	db              *sql.DB
	opened          bool
	identity        sourceFileIdentity
	selectBatchSQL  string
	presentColNames map[string]bool
}

// NewLocalReadOnlyBackfillSource constructs a local immutable read-only source
// reader for sourceDBPath, refusing any path inside forbiddenTargetDir.
func NewLocalReadOnlyBackfillSource(sourceDBPath, forbiddenTargetDir string) *LocalReadOnlyBackfillSource {
	return NewLocalReadOnlyBackfillSourceWithAllowedRoot(sourceDBPath, forbiddenTargetDir, "")
}

// NewLocalReadOnlyBackfillSourceWithAllowedRoot constructs a local immutable
// read-only source reader for sourceDBPath, refusing any path inside
// forbiddenTargetDir or resolving outside allowedSourceRoot when non-empty.
func NewLocalReadOnlyBackfillSourceWithAllowedRoot(sourceDBPath, forbiddenTargetDir, allowedSourceRoot string) *LocalReadOnlyBackfillSource {
	return &LocalReadOnlyBackfillSource{
		sourceDBPath:       strings.TrimSpace(sourceDBPath),
		forbiddenTargetDir: strings.TrimSpace(forbiddenTargetDir),
		allowedSourceRoot:  strings.TrimSpace(allowedSourceRoot),
	}
}

func (s *LocalReadOnlyBackfillSource) Open(ctx context.Context, expectedSHA256 string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
		s.opened = false
	}

	expectedDigest := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if expectedDigest == "" {
		return fmt.Errorf("%w: expected source digest is required", ErrBackfillSourceUnavailable)
	}
	if err := checkSourcePathSafe(s.sourceDBPath, s.forbiddenTargetDir, s.allowedSourceRoot); err != nil {
		return err
	}
	if err := checkSidecarsAbsentOrEmpty(s.sourceDBPath); err != nil {
		return err
	}

	file, identity, err := openVerifiedRegularReadOnly(s.sourceDBPath)
	if err != nil {
		return err
	}
	actualDigest, hashErr := hashFileSHA256(ctx, file)
	_ = file.Close()
	if hashErr != nil {
		return hashErr
	}
	if actualDigest != expectedDigest {
		return fmt.Errorf("%w: source digest mismatch", ErrBackfillSourceChanged)
	}

	if err := checkSourcePathSafe(s.sourceDBPath, s.forbiddenTargetDir, s.allowedSourceRoot); err != nil {
		return err
	}
	if err := checkSidecarsAbsentOrEmpty(s.sourceDBPath); err != nil {
		return err
	}
	if err := recheckVerifiedRegularFile(s.sourceDBPath, identity); err != nil {
		return err
	}

	absPath, err := filepath.Abs(s.sourceDBPath)
	if err != nil {
		return fmt.Errorf("%w: resolve source database path: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	uriPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	dsn := &url.URL{Scheme: "file", Path: uriPath}
	q := dsn.Query()
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	q.Add("_pragma", "query_only(1)")
	dsn.RawQuery = q.Encode()

	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return fmt.Errorf("%w: open sqlite source: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		if driftErr := checkSourceAndSidecars(s.sourceDBPath, identity); driftErr != nil {
			return driftErr
		}
		return fmt.Errorf("%w: ping sqlite source: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}

	presentCols, err := inspectSourceUsageEventColumns(ctx, db)
	if err != nil {
		_ = db.Close()
		if driftErr := checkSourceAndSidecars(s.sourceDBPath, identity); driftErr != nil {
			return driftErr
		}
		return err
	}
	for _, required := range []string{"id", "event_hash", "timestamp_ms"} {
		if !presentCols[required] {
			_ = db.Close()
			return fmt.Errorf("%w: source usage_events table missing required column %q", ErrBackfillSourceUnavailable, required)
		}
	}

	if err := checkSourcePathSafe(s.sourceDBPath, s.forbiddenTargetDir, s.allowedSourceRoot); err != nil {
		_ = db.Close()
		return err
	}
	if err := checkSourceAndSidecars(s.sourceDBPath, identity); err != nil {
		_ = db.Close()
		return err
	}

	s.db = db
	s.identity = identity
	s.presentColNames = presentCols
	s.selectBatchSQL = buildSourceBatchSelectSQL(presentCols)
	s.opened = true
	return nil
}

func (s *LocalReadOnlyBackfillSource) ReadBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]HistoricalBackfillRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.opened || s.db == nil {
		return nil, fmt.Errorf("%w: source database is not open", ErrBackfillSourceUnavailable)
	}
	if err := s.recheckLocked(); err != nil {
		return nil, err
	}
	if maxID <= 0 || afterID >= maxID || limit <= 0 {
		if err := s.recheckLocked(); err != nil {
			return nil, err
		}
		return nil, nil
	}

	rows, queryErr := s.db.QueryContext(ctx, s.selectBatchSQL, afterID, maxID, beforeTimestampMS, limit)
	if queryErr != nil {
		if driftErr := s.recheckLocked(); driftErr != nil {
			return nil, driftErr
		}
		return nil, queryErr
	}

	result := make([]HistoricalBackfillRow, 0, min(limit, 512))
	var scanErr error
	for rows.Next() {
		var row HistoricalBackfillRow
		scanErr = rows.Scan(
			&row.ID,
			&row.RequestID,
			&row.EventHash,
			&row.TimestampMS,
			&row.Timestamp,
			&row.Provider,
			&row.ExecutorType,
			&row.Model,
			&row.Endpoint,
			&row.Method,
			&row.Path,
			&row.ClientIP,
			&row.XForwardedFor,
			&row.UserAgent,
			&row.AuthType,
			&row.AuthIndex,
			&row.Source,
			&row.SourceHash,
			&row.APIKeyHash,
			&row.AccountSnapshot,
			&row.AuthLabelSnapshot,
			&row.AuthFileSnapshot,
			&row.AuthProviderSnapshot,
			&row.AuthAccountIDSnapshot,
			&row.AuthProjectIDSnapshot,
			&row.AuthSnapshotAtMS,
			&row.RequestedModel,
			&row.ResolvedModel,
			&row.ReasoningEffort,
			&row.ServiceTier,
			&row.RequestServiceTier,
			&row.ResponseServiceTier,
			&row.CacheInputMode,
			&row.InputTokens,
			&row.OutputTokens,
			&row.ReasoningTokens,
			&row.CachedTokens,
			&row.CacheTokens,
			&row.CacheReadTokens,
			&row.CacheCreationTokens,
			&row.NormalizedUncachedInput,
			&row.NormalizedTotalInput,
			&row.NormalizedCacheRead,
			&row.NormalizedCacheCreation,
			&row.TotalTokens,
			&row.LatencyMS,
			&row.TTFTMS,
			&row.Failed,
			&row.FailStatusCode,
			&row.FailSummary,
			&row.ResponseMetadataJSON,
			&row.HeaderQuotaRecoverAtMS,
			&row.HeaderQuotaUsedPercent,
			&row.HeaderQuotaPlanType,
			&row.HeaderErrorKind,
			&row.HeaderErrorCode,
			&row.HeaderTraceID,
			&row.FailBody,
			&row.RawJSON,
			&row.ResponseModel,
			&row.SessionID,
			&row.ParentSessionID,
			&row.AccessTokenSHA256,
			&row.Generate,
			&row.Stream,
			&row.CreatedAtMS,
		)
		if scanErr != nil {
			break
		}
		result = append(result, row)
	}
	rowsErr := rows.Err()
	_ = rows.Close()

	if driftErr := s.recheckLocked(); driftErr != nil {
		return nil, driftErr
	}
	if scanErr != nil {
		return nil, scanErr
	}
	if rowsErr != nil {
		return nil, rowsErr
	}
	return result, nil
}

func (s *LocalReadOnlyBackfillSource) ReadColdDaySummaries(ctx context.Context, maxID, beforeTimestampMS int64) (map[string]HistoricalColdDaySummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.opened || s.db == nil {
		return nil, fmt.Errorf("%w: source database is not open", ErrBackfillSourceUnavailable)
	}
	if err := s.recheckLocked(); err != nil {
		return nil, err
	}
	if maxID <= 0 {
		if err := s.recheckLocked(); err != nil {
			return nil, err
		}
		return map[string]HistoricalColdDaySummary{}, nil
	}

	expr := func(name, fallback string) string {
		if s.presentColNames[name] {
			return name
		}
		return fallback
	}
	intExpr := func(name string) string {
		if s.presentColNames[name] {
			return "coalesce(" + name + ", 0)"
		}
		return "0"
	}
	modelExpr := "''"
	if s.presentColNames["model"] {
		modelExpr = "coalesce(model, '')"
	}

	query := fmt.Sprintf(`select
		strftime('%%Y-%%m-%%d', timestamp_ms / 1000, 'unixepoch') as utc_day,
		timestamp_ms,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s,
		%s
		from usage_events
		where id <= ? and timestamp_ms < ?
		order by id asc`,
		modelExpr,
		expr("provider", "null"),
		expr("executor_type", "null"),
		expr("auth_type", "null"),
		expr("auth_provider_snapshot", "null"),
		expr("requested_model", "null"),
		expr("resolved_model", "null"),
		expr("cache_input_mode", "null"),
		intExpr("input_tokens"),
		intExpr("output_tokens"),
		intExpr("reasoning_tokens"),
		intExpr("cached_tokens"),
		intExpr("cache_tokens"),
		intExpr("cache_read_tokens"),
		intExpr("cache_creation_tokens"),
		expr("normalized_total_input_tokens", "null"),
		intExpr("total_tokens"),
		expr("raw_json", "null"),
	)

	rows, queryErr := s.db.QueryContext(ctx, query, maxID, beforeTimestampMS)
	if queryErr != nil {
		if driftErr := s.recheckLocked(); driftErr != nil {
			return nil, driftErr
		}
		return nil, queryErr
	}

	summaries := make(map[string]HistoricalColdDaySummary)
	var scanErr error
	for rows.Next() {
		var (
			day sql.NullString
			in  upgradebackfill.UsageEventNormalizationInput
		)
		scanErr = rows.Scan(
			&day,
			&in.TimestampMS,
			&in.Model,
			&in.Provider,
			&in.ExecutorType,
			&in.AuthType,
			&in.AuthProviderSnapshot,
			&in.RequestedModel,
			&in.ResolvedModel,
			&in.CacheInputMode,
			&in.InputTokens,
			&in.OutputTokens,
			&in.ReasoningTokens,
			&in.CachedTokens,
			&in.CacheTokens,
			&in.CacheReadTokens,
			&in.CacheCreationTokens,
			&in.NormalizedTotalInputTokens,
			&in.TotalTokens,
			&in.RawJSON,
		)
		if scanErr != nil {
			break
		}
		expectedTotal := upgradebackfill.NormalizedTotalTokens(&in)
		summary := summaries[day.String]
		summary.Day = day.String
		summary.Count++
		summary.InputTokens += in.InputTokens
		summary.OutputTokens += in.OutputTokens
		summary.ReasoningTokens += in.ReasoningTokens
		summary.TotalTokens += expectedTotal
		summaries[day.String] = summary
	}
	rowsErr := rows.Err()
	_ = rows.Close()

	if driftErr := s.recheckLocked(); driftErr != nil {
		return nil, driftErr
	}
	if scanErr != nil {
		return nil, scanErr
	}
	if rowsErr != nil {
		return nil, rowsErr
	}
	return summaries, nil
}

func (s *LocalReadOnlyBackfillSource) ReadColdHashBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]historicalColdHashRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.opened || s.db == nil {
		return nil, fmt.Errorf("%w: source database is not open", ErrBackfillSourceUnavailable)
	}
	if err := s.recheckLocked(); err != nil {
		return nil, err
	}
	if maxID <= 0 || afterID >= maxID || limit <= 0 {
		if err := s.recheckLocked(); err != nil {
			return nil, err
		}
		return nil, nil
	}

	rows, queryErr := s.db.QueryContext(ctx, `select id, coalesce(event_hash, '')
		from usage_events
		where id > ? and id <= ? and timestamp_ms < ?
		order by id asc
		limit ?`, afterID, maxID, beforeTimestampMS, limit)
	if queryErr != nil {
		if driftErr := s.recheckLocked(); driftErr != nil {
			return nil, driftErr
		}
		return nil, queryErr
	}

	out := make([]historicalColdHashRow, 0, min(limit, 1024))
	var scanErr error
	for rows.Next() {
		var item historicalColdHashRow
		scanErr = rows.Scan(&item.ID, &item.EventHash)
		if scanErr != nil {
			break
		}
		out = append(out, item)
	}
	rowsErr := rows.Err()
	_ = rows.Close()

	if driftErr := s.recheckLocked(); driftErr != nil {
		return nil, driftErr
	}
	if scanErr != nil {
		return nil, scanErr
	}
	if rowsErr != nil {
		return nil, rowsErr
	}
	return out, nil
}

func (s *LocalReadOnlyBackfillSource) VerifyFinalIntegrity(ctx context.Context, expectedSHA256 string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	expectedDigest := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if expectedDigest == "" {
		return fmt.Errorf("%w: expected source digest is required", ErrBackfillSourceUnavailable)
	}
	if err := checkSourcePathSafe(s.sourceDBPath, s.forbiddenTargetDir, s.allowedSourceRoot); err != nil {
		return err
	}
	if err := checkSidecarsAbsentOrEmpty(s.sourceDBPath); err != nil {
		return err
	}

	file, identity, err := openVerifiedRegularReadOnly(s.sourceDBPath)
	if err != nil {
		return err
	}
	if s.opened && !sourceIdentitiesEqual(identity, s.identity) {
		_ = file.Close()
		return fmt.Errorf("%w: source file identity changed before final verification", ErrBackfillSourceChanged)
	}

	actualDigest, hashErr := hashFileSHA256(ctx, file)
	_ = file.Close()
	if hashErr != nil {
		return hashErr
	}
	if actualDigest != expectedDigest {
		return fmt.Errorf("%w: source digest mismatch during final verification", ErrBackfillSourceChanged)
	}
	if err := checkSourcePathSafe(s.sourceDBPath, s.forbiddenTargetDir, s.allowedSourceRoot); err != nil {
		return err
	}
	if err := checkSourceAndSidecars(s.sourceDBPath, identity); err != nil {
		return err
	}
	return nil
}

func (s *LocalReadOnlyBackfillSource) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		err := s.db.Close()
		s.db = nil
		s.opened = false
		return err
	}
	s.opened = false
	return nil
}

func (s *LocalReadOnlyBackfillSource) recheckLocked() error {
	if err := checkSourcePathSafe(s.sourceDBPath, s.forbiddenTargetDir, s.allowedSourceRoot); err != nil {
		return err
	}
	return checkSourceAndSidecars(s.sourceDBPath, s.identity)
}

func checkSourceAndSidecars(sourceDBPath string, identity sourceFileIdentity) error {
	if err := checkSidecarsAbsentOrEmpty(sourceDBPath); err != nil {
		return err
	}
	return recheckVerifiedRegularFile(sourceDBPath, identity)
}

func checkSourcePathSafe(sourceDBPath, forbiddenTargetDir, allowedSourceRoot string) error {
	if strings.TrimSpace(sourceDBPath) == "" {
		return fmt.Errorf("%w: source database path is empty", ErrBackfillSourceUnavailable)
	}
	absSource, err := filepath.Abs(sourceDBPath)
	if err != nil {
		return fmt.Errorf("%w: resolve source database path: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	absSource = filepath.Clean(absSource)

	var sourceLstatInfo os.FileInfo
	if lstatInfo, lstatErr := os.Lstat(absSource); lstatErr == nil {
		if lstatInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: source path must not be a symlink", ErrBackfillSourceUnavailable)
		}
		if !lstatInfo.Mode().IsRegular() {
			return fmt.Errorf("%w: source path is not a regular file", ErrBackfillSourceUnavailable)
		}
		sourceLstatInfo = lstatInfo
	} else if !os.IsNotExist(lstatErr) {
		return fmt.Errorf("%w: inspect source database path: %v", ErrBackfillSourceUnavailable, redactOSError(lstatErr))
	}

	if trimmedAllowed := strings.TrimSpace(allowedSourceRoot); trimmedAllowed != "" {
		absAllowed, err := filepath.Abs(trimmedAllowed)
		if err != nil {
			return fmt.Errorf("%w: resolve allowed source root: %v", ErrBackfillSourceUnavailable, redactOSError(err))
		}
		absAllowed = filepath.Clean(absAllowed)
		resolvedAllowed, err := filepath.EvalSymlinks(absAllowed)
		if err != nil {
			return fmt.Errorf("%w: resolve allowed source root: %v", ErrBackfillSourceUnavailable, redactOSError(err))
		}
		resolvedAllowed = filepath.Clean(resolvedAllowed)
		allowedInfo, err := os.Stat(resolvedAllowed)
		if err != nil || !allowedInfo.IsDir() {
			return fmt.Errorf("%w: allowed source root is not an accessible directory", ErrBackfillSourceUnavailable)
		}

		resolvedParent, err := filepath.EvalSymlinks(filepath.Dir(absSource))
		if err != nil {
			return fmt.Errorf("%w: resolve source parent directory: %v", ErrBackfillSourceUnavailable, redactOSError(err))
		}
		resolvedParent = filepath.Clean(resolvedParent)
		if !isPathInsideDir(resolvedParent, resolvedAllowed) {
			return fmt.Errorf("%w: source path resolves outside allowed source root", ErrBackfillSourceUnavailable)
		}
	}

	if strings.TrimSpace(forbiddenTargetDir) == "" {
		return nil
	}
	absForbidden, err := filepath.Abs(forbiddenTargetDir)
	if err != nil {
		return fmt.Errorf("%w: resolve forbidden target directory: %v", ErrBackfillSourceUnavailable, redactOSError(err))
	}
	absForbidden = filepath.Clean(absForbidden)

	if isPathInsideDir(absSource, absForbidden) {
		return fmt.Errorf("%w: source path resolves inside target data directory", ErrBackfillSourceUnavailable)
	}

	resolvedForbidden, resolvedForbiddenErr := filepath.EvalSymlinks(absForbidden)
	if resolvedForbiddenErr == nil && isPathInsideDir(absSource, resolvedForbidden) {
		return fmt.Errorf("%w: source path resolves inside target data directory", ErrBackfillSourceUnavailable)
	}

	parentDir := filepath.Dir(absSource)
	if resolvedParent, parentErr := filepath.EvalSymlinks(parentDir); parentErr == nil {
		resolvedSource := filepath.Join(resolvedParent, filepath.Base(absSource))
		if isPathInsideDir(resolvedSource, absForbidden) ||
			(resolvedForbiddenErr == nil && isPathInsideDir(resolvedSource, resolvedForbidden)) {
			return fmt.Errorf("%w: source path resolves inside target data directory", ErrBackfillSourceUnavailable)
		}
	}

	if forbiddenInfo, forbiddenErr := os.Stat(absForbidden); forbiddenErr == nil {
		cur := parentDir
		for {
			if curInfo, curErr := os.Stat(cur); curErr == nil && os.SameFile(curInfo, forbiddenInfo) {
				return fmt.Errorf("%w: source path resolves inside target data directory", ErrBackfillSourceUnavailable)
			}
			next := filepath.Dir(cur)
			if next == cur {
				break
			}
			cur = next
		}
	}

	if sourceLstatInfo != nil {
		targetDBPath := filepath.Join(absForbidden, "usage.sqlite")
		if targetDBInfo, targetDBErr := os.Stat(targetDBPath); targetDBErr == nil && os.SameFile(sourceLstatInfo, targetDBInfo) {
			return fmt.Errorf("%w: source path resolves to target database", ErrBackfillSourceUnavailable)
		}
	}
	return nil
}

func isPathInsideDir(targetPath, dirPath string) bool {
	targetClean := filepath.Clean(targetPath)
	dirClean := filepath.Clean(dirPath)
	if targetClean == dirClean {
		return true
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if strings.EqualFold(targetClean, dirClean) {
			return true
		}
	}
	rel, err := filepath.Rel(dirClean, targetClean)
	if err != nil {
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			prefix := strings.ToLower(dirClean)
			if !strings.HasSuffix(prefix, string(filepath.Separator)) {
				prefix += string(filepath.Separator)
			}
			return strings.HasPrefix(strings.ToLower(targetClean), prefix)
		}
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func checkSidecarsAbsentOrEmpty(sourceDBPath string) error {
	for _, suffix := range []string{"-wal", "-journal"} {
		sidecar := sourceDBPath + suffix
		info, err := os.Lstat(sidecar)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("%w: inspect source %s sidecar: %v", ErrBackfillSourceUnavailable, suffix, redactOSError(err))
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: source %s sidecar must be a regular file", ErrBackfillSourceUnavailable, suffix)
		}
		if info.Size() != 0 {
			return fmt.Errorf("%w: source %s sidecar is non-empty (%d bytes)", ErrBackfillSourceSidecarPresent, suffix, info.Size())
		}
	}
	return nil
}

func hashFileSHA256(ctx context.Context, file *os.File) (string, error) {
	hasher := sha256.New()
	buf := make([]byte, historicalBackfillHashChunkBytes)
	for {
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := file.Read(buf)
		if n > 0 {
			_, _ = hasher.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("%w: read source database for digest verification: %v", ErrBackfillSourceUnavailable, redactOSError(err))
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func inspectSourceUsageEventColumns(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `pragma table_info(usage_events)`)
	if err != nil {
		return nil, fmt.Errorf("%w: inspect source usage_events columns: %v", ErrBackfillSourceUnavailable, err)
	}
	defer func() { _ = rows.Close() }()

	cols := make(map[string]bool)
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return nil, fmt.Errorf("%w: scan source usage_events column: %v", ErrBackfillSourceUnavailable, err)
		}
		cols[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: read source usage_events columns: %v", ErrBackfillSourceUnavailable, err)
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("%w: source usage_events table not found", ErrBackfillSourceUnavailable)
	}
	return cols, nil
}

func buildSourceBatchSelectSQL(present map[string]bool) string {
	exprs := make([]string, 0, len(usageEventsSelectColumns))
	for _, spec := range usageEventsSelectColumns {
		if present[spec.name] {
			if spec.expr != nil {
				exprs = append(exprs, spec.expr(spec.name))
			} else {
				exprs = append(exprs, spec.name)
			}
		} else {
			exprs = append(exprs, spec.fallback)
		}
	}
	return fmt.Sprintf(`select %s
		from usage_events
		where id > ? and id <= ? and timestamp_ms < ?
		order by id asc
		limit ?`, strings.Join(exprs, ", "))
}

// UpgradeHistoricalBackfillOptions configures UpgradeHistoricalBackfillWorker.
// Zero durations and counts fall back to production defaults; negative
// durations clamp to zero (useful in tests).
// PauseRetryInterval is the base delay. Repeated source changes and batch
// failures without cursor progress wait up to three times this interval.
type UpgradeHistoricalBackfillOptions struct {
	BatchSize            int
	BatchInterval        time.Duration
	PauseRetryInterval   time.Duration
	InitialDelay         time.Duration
	WakeDebounceInterval time.Duration
	WakeEveryNBatches    int
	MaxBatchesPerBurst   int
	ForbiddenTargetDir   string
	SourceFactory        func(sourcePath string) HistoricalBackfillSource
	WakeRollups          func()
	OnCompleted          func()
}

// UpgradeHistoricalBackfillWorker incrementally streams cold-window
// usage_events from the frozen legacy source database into the live v2 target
// database while yielding cleanly to live collector traffic and write holds.
type UpgradeHistoricalBackfillWorker struct {
	db                   *sql.DB
	repo                 *upgradebackfill.Repository
	batchSize            int
	batchInterval        time.Duration
	pauseRetryInterval   time.Duration
	initialDelay         time.Duration
	wakeDebounceInterval time.Duration
	wakeEveryNBatches    int
	maxBatchesPerBurst   int
	forbiddenTargetDir   string
	sourceFactory        func(sourcePath string) HistoricalBackfillSource
	wakeRollups          func()
	onCompleted          func()
	onCompletedOnce      sync.Once
	lifecycle            workerLifecycle
}

// NewUpgradeHistoricalBackfillWorker constructs an UpgradeHistoricalBackfillWorker.
func NewUpgradeHistoricalBackfillWorker(st *store.Store, opts UpgradeHistoricalBackfillOptions) *UpgradeHistoricalBackfillWorker {
	var sqlDB *sql.DB
	if st != nil {
		sqlDB = st.SQLDB()
	}

	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = defaultHistoricalBackfillBatchSize
	}
	batchInterval := normalizeWorkerDuration(opts.BatchInterval, defaultHistoricalBackfillBatchInterval)
	pauseRetryInterval := normalizeWorkerDuration(opts.PauseRetryInterval, defaultHistoricalBackfillPauseRetryInterval)
	initialDelay := normalizeWorkerDuration(opts.InitialDelay, defaultHistoricalBackfillInitialDelay)
	wakeDebounceInterval := normalizeWorkerDuration(opts.WakeDebounceInterval, defaultHistoricalBackfillWakeDebounceInterval)

	wakeEveryNBatches := opts.WakeEveryNBatches
	if wakeEveryNBatches <= 0 {
		wakeEveryNBatches = defaultHistoricalBackfillWakeEveryNBatches
	}
	maxBatchesPerBurst := opts.MaxBatchesPerBurst
	if maxBatchesPerBurst <= 0 {
		maxBatchesPerBurst = defaultHistoricalBackfillMaxBatchesPerBurst
	}

	sourceFactory := opts.SourceFactory
	if sourceFactory == nil {
		forbiddenDir := strings.TrimSpace(opts.ForbiddenTargetDir)
		sourceFactory = func(sourcePath string) HistoricalBackfillSource {
			return NewLocalReadOnlyBackfillSource(sourcePath, forbiddenDir)
		}
	}

	return &UpgradeHistoricalBackfillWorker{
		db:                   sqlDB,
		repo:                 upgradebackfill.New(sqlDB),
		batchSize:            batchSize,
		batchInterval:        batchInterval,
		pauseRetryInterval:   pauseRetryInterval,
		initialDelay:         initialDelay,
		wakeDebounceInterval: wakeDebounceInterval,
		wakeEveryNBatches:    wakeEveryNBatches,
		maxBatchesPerBurst:   maxBatchesPerBurst,
		forbiddenTargetDir:   strings.TrimSpace(opts.ForbiddenTargetDir),
		sourceFactory:        sourceFactory,
		wakeRollups:          opts.WakeRollups,
		onCompleted:          opts.OnCompleted,
	}
}

func normalizeWorkerDuration(value, fallback time.Duration) time.Duration {
	if value == 0 {
		return fallback
	}
	if value < 0 {
		return 0
	}
	return value
}

func (w *UpgradeHistoricalBackfillWorker) invokeOnCompleted() {
	w.onCompletedOnce.Do(func() {
		if w.onCompleted != nil {
			w.onCompleted()
		}
	})
}

// Start checks whether a deferred historical backfill record is pending. When
// no record exists or the record is already completed, Start invokes OnCompleted
// synchronously and returns without spawning a background goroutine.
func (w *UpgradeHistoricalBackfillWorker) Start(ctx context.Context) {
	if w == nil || w.db == nil || w.repo == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}

	rec, found, err := w.repo.Get(ctx)
	if err == nil {
		if !found || rec.Status == model.UpgradeBackfillStatusCompleted {
			w.invokeOnCompleted()
			return
		}
		if rec.Status == model.UpgradeBackfillStatusFailed {
			log.Printf("[upgrade-backfill] deferred historical backfill is in terminal failed state; downstream jobs remain paused: %s", rec.LastError)
			return
		}
	} else if ctx.Err() != nil {
		return
	}

	w.lifecycle.goRun(ctx, func() {
		w.run(ctx, waitForContextDelay)
	})
}

// Wait blocks until the background backfill goroutine (if any) exits.
func (w *UpgradeHistoricalBackfillWorker) Wait() {
	if w == nil {
		return
	}
	w.lifecycle.wait()
}

func (w *UpgradeHistoricalBackfillWorker) run(ctx context.Context, waitForPause func(context.Context, time.Duration) bool) {
	if w.initialDelay > 0 && !waitForContextDelay(ctx, w.initialDelay) {
		return
	}

	var (
		source                 HistoricalBackfillSource
		batchesSinceWake       int
		pendingInsertedForWake int64
		lastWakeAt             = time.Now()
	)
	closeSource := func() {
		if source != nil {
			_ = source.Close()
			source = nil
		}
	}
	retireAndCloseSource := func(sourcePath string) {
		if source == nil {
			return
		}
		if retirer, ok := source.(historicalBackfillRetirer); ok {
			retireCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := retirer.Retire(retireCtx); err != nil {
				log.Printf("[upgrade-backfill] retire backfill reader helper failed: %s", sanitizeBackfillErrorMessage(err.Error(), sourcePath, w.forbiddenTargetDir))
			}
			cancel()
		}
		closeSource()
	}
	defer closeSource()

	// Reopening a frozen source hashes it again. Count consecutive costly
	// retries only within this run; opening successfully is not progress.
	failures := 0
	pause := func(costly bool) bool {
		delay := w.pauseRetryInterval
		if costly {
			failures = min(failures+1, 3)
			const maxDelay = time.Duration(1<<63 - 1)
			if delay > maxDelay/time.Duration(failures) {
				delay = maxDelay
			} else {
				delay *= time.Duration(failures)
			}
		} else {
			failures = 0
		}
		return waitForPause(ctx, delay)
	}

	for ctx.Err() == nil {
		rec, found, err := w.repo.Get(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[upgrade-backfill] read backfill state failed: %v", err)
			if !pause(false) {
				return
			}
			continue
		}
		if !found || rec.Status == model.UpgradeBackfillStatusCompleted {
			retireAndCloseSource(rec.SourcePath)
			w.invokeOnCompleted()
			return
		}
		if rec.Status == model.UpgradeBackfillStatusFailed {
			retireAndCloseSource(rec.SourcePath)
			return
		}

		if source == nil {
			candidate := w.sourceFactory(rec.SourcePath)
			if candidate == nil {
				_ = w.markPaused(ctx, rec.SourcePath, "historical backfill source factory returned nil")
				if !pause(false) {
					return
				}
				continue
			}
			if err := candidate.Open(ctx, rec.SourceDBSHA256); err != nil {
				_ = candidate.Close()
				if ctx.Err() != nil {
					return
				}
				log.Printf("[upgrade-backfill] source open paused backfill: %s", sanitizeBackfillErrorMessage(err.Error(), rec.SourcePath, w.forbiddenTargetDir))
				_ = w.markPaused(ctx, rec.SourcePath, err.Error())
				if !pause(!transientBackfillPause(err)) {
					return
				}
				continue
			}
			source = candidate
			if rec.Status != model.UpgradeBackfillStatusRunning && rec.Status != model.UpgradeBackfillStatusVerifying {
				if err := w.markRunning(ctx); err != nil {
					if errors.Is(err, upgradebackfill.ErrAlreadyCompleted) {
						retireAndCloseSource(rec.SourcePath)
						w.invokeOnCompleted()
						return
					}
					if errors.Is(err, upgradebackfill.ErrAlreadyFailed) {
						retireAndCloseSource(rec.SourcePath)
						return
					}
					if ctx.Err() != nil {
						return
					}
					closeSource()
					_ = w.markPaused(ctx, rec.SourcePath, err.Error())
					if !pause(!transientBackfillPause(err)) {
						return
					}
					continue
				}
			}
		}

		cursor := rec.CursorSourceEventID
		burstCount := 0
		needPauseRetry := false
		costlyRetry := false
		for burstCount < w.maxBatchesPerBurst && ctx.Err() == nil {
			rows, readErr := source.ReadBatch(ctx, cursor, rec.SourceMaxEventID, rec.HotCutoffTimestampMS, w.batchSize)
			if readErr != nil {
				if ctx.Err() != nil {
					closeSource()
					return
				}
				if errors.Is(readErr, ErrBackfillRowTooLarge) {
					outcome := w.failVerification(ctx, rec.SourcePath, "source row exceeds backfill transport limit", readErr)
					switch outcome {
					case verifyOutcomeCompleted:
						retireAndCloseSource(rec.SourcePath)
						w.invokeOnCompleted()
						return
					case verifyOutcomeFailed:
						retireAndCloseSource(rec.SourcePath)
						return
					case verifyOutcomeCanceled:
						closeSource()
						return
					default:
						closeSource()
						needPauseRetry = true
						costlyRetry = outcome == verifyOutcomeBackoff
					}
					break
				}
				closeSource()
				log.Printf("[upgrade-backfill] source read paused backfill: %s", sanitizeBackfillErrorMessage(readErr.Error(), rec.SourcePath, w.forbiddenTargetDir))
				_ = w.markPaused(ctx, rec.SourcePath, readErr.Error())
				needPauseRetry = true
				costlyRetry = !transientBackfillPause(readErr)
				break
			}

			if len(rows) == 0 {
				outcome := w.verifyAndComplete(ctx, source, rec)
				switch outcome {
				case verifyOutcomeCompleted:
					retireAndCloseSource(rec.SourcePath)
					if w.wakeRollups != nil {
						w.wakeRollups()
					}
					w.invokeOnCompleted()
					return
				case verifyOutcomeFailed:
					retireAndCloseSource(rec.SourcePath)
					return
				case verifyOutcomeCanceled:
					closeSource()
					return
				case verifyOutcomePaused, verifyOutcomeBackoff:
					closeSource()
					needPauseRetry = true
					costlyRetry = outcome == verifyOutcomeBackoff
				}
				break
			}

			lastSourceID := rows[len(rows)-1].ID
			if lastSourceID <= cursor {
				closeSource()
				if ctx.Err() != nil {
					return
				}
				cursorErr := fmt.Errorf("historical backfill source cursor did not advance (last_id=%d cursor=%d)", lastSourceID, cursor)
				log.Printf("[upgrade-backfill] source batch paused backfill: %v", cursorErr)
				_ = w.markPaused(ctx, rec.SourcePath, cursorErr.Error())
				needPauseRetry = true
				costlyRetry = true
				break
			}
			prepared, prepErr := prepareHistoricalBackfillRows(rows)
			if prepErr != nil {
				closeSource()
				if ctx.Err() != nil {
					return
				}
				log.Printf("[upgrade-backfill] batch preparation paused backfill: %v", prepErr)
				_ = w.markPaused(ctx, rec.SourcePath, prepErr.Error())
				needPauseRetry = true
				costlyRetry = true
				break
			}
			insertedDelta, commitErr := w.commitBackfillBatchWithRetry(ctx, prepared, lastSourceID)
			if commitErr != nil {
				if errors.Is(commitErr, upgradebackfill.ErrAlreadyCompleted) {
					retireAndCloseSource(rec.SourcePath)
					w.invokeOnCompleted()
					return
				}
				if errors.Is(commitErr, upgradebackfill.ErrAlreadyFailed) {
					retireAndCloseSource(rec.SourcePath)
					return
				}
				if ctx.Err() != nil {
					return
				}
				closeSource()
				log.Printf("[upgrade-backfill] batch commit paused backfill: %s", sanitizeBackfillErrorMessage(commitErr.Error(), rec.SourcePath, w.forbiddenTargetDir))
				_ = w.markPaused(ctx, rec.SourcePath, commitErr.Error())
				needPauseRetry = true
				costlyRetry = !transientBackfillPause(commitErr)
				break
			}

			cursor = lastSourceID
			failures = 0
			burstCount++
			batchesSinceWake++
			pendingInsertedForWake += insertedDelta

			if w.wakeRollups != nil && pendingInsertedForWake > 0 &&
				(batchesSinceWake >= w.wakeEveryNBatches || time.Since(lastWakeAt) >= w.wakeDebounceInterval) {
				w.wakeRollups()
				batchesSinceWake = 0
				pendingInsertedForWake = 0
				lastWakeAt = time.Now()
			}

			if w.batchInterval > 0 && !waitForContextDelay(ctx, w.batchInterval) {
				return
			}
		}

		if needPauseRetry && !pause(costlyRetry) {
			return
		}
	}
}

// Transport interruptions, sidecars and lock contention keep the base delay.
func transientBackfillPause(err error) bool {
	return errors.Is(err, ErrBackfillSourceUnavailable) || errors.Is(err, ErrBackfillSourceSidecarPresent) || sqliteutil.IsBusyError(err)
}

type verifyOutcome uint8

const (
	verifyOutcomeCompleted verifyOutcome = iota
	verifyOutcomePaused
	verifyOutcomeBackoff
	verifyOutcomeFailed
	verifyOutcomeCanceled
)

func verificationPause(err error) verifyOutcome {
	if transientBackfillPause(err) {
		return verifyOutcomePaused
	}
	return verifyOutcomeBackoff
}

func (w *UpgradeHistoricalBackfillWorker) verifyAndComplete(
	ctx context.Context,
	source HistoricalBackfillSource,
	rec model.UpgradeHistoricalBackfill,
) verifyOutcome {
	if err := w.markVerifying(ctx); err != nil {
		if errors.Is(err, upgradebackfill.ErrAlreadyCompleted) {
			return verifyOutcomeCompleted
		}
		if errors.Is(err, upgradebackfill.ErrAlreadyFailed) {
			return verifyOutcomeFailed
		}
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		_ = w.markPaused(ctx, rec.SourcePath, err.Error())
		return verificationPause(err)
	}

	if err := source.VerifyFinalIntegrity(ctx, rec.SourceDBSHA256); err != nil {
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		if errors.Is(err, ErrBackfillSourceUnavailable) || errors.Is(err, ErrBackfillSourceSidecarPresent) {
			_ = w.markPaused(ctx, rec.SourcePath, err.Error())
			return verifyOutcomePaused
		}
		return w.failVerification(ctx, rec.SourcePath, "final integrity check failed", err)
	}

	sourceSummaries, err := source.ReadColdDaySummaries(ctx, rec.SourceMaxEventID, rec.HotCutoffTimestampMS)
	if err != nil {
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		if transientBackfillPause(err) {
			_ = w.markPaused(ctx, rec.SourcePath, err.Error())
			return verifyOutcomePaused
		}
		return w.failVerification(ctx, rec.SourcePath, "cold day summary read failed", err)
	}

	targetSummaries, err := w.readTargetColdDaySummaries(ctx, rec.HotCutoffTimestampMS)
	if err != nil {
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		_ = w.markPaused(ctx, rec.SourcePath, fmt.Sprintf("read target cold day summaries: %v", err))
		return verificationPause(err)
	}

	if err := compareColdDaySummaries(sourceSummaries, targetSummaries); err != nil {
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		return w.failVerification(ctx, rec.SourcePath, "cold day summary verification failed", err)
	}

	if err := w.verifyColdHashesPresent(ctx, source, rec.SourceMaxEventID, rec.HotCutoffTimestampMS); err != nil {
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		if transientBackfillPause(err) {
			_ = w.markPaused(ctx, rec.SourcePath, err.Error())
			return verifyOutcomePaused
		}
		return w.failVerification(ctx, rec.SourcePath, "cold event hash verification failed", err)
	}

	if err := w.markCompleted(ctx); err != nil {
		if errors.Is(err, upgradebackfill.ErrAlreadyCompleted) {
			return verifyOutcomeCompleted
		}
		if errors.Is(err, upgradebackfill.ErrAlreadyFailed) {
			return verifyOutcomeFailed
		}
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		_ = w.markPaused(ctx, rec.SourcePath, err.Error())
		return verificationPause(err)
	}
	return verifyOutcomeCompleted
}

func (w *UpgradeHistoricalBackfillWorker) failVerification(ctx context.Context, sourcePath, label string, err error) verifyOutcome {
	if ctx.Err() != nil {
		return verifyOutcomeCanceled
	}
	sanitized := sanitizeBackfillErrorMessage(err.Error(), sourcePath, w.forbiddenTargetDir)
	log.Printf("[upgrade-backfill] %s: %s", label, sanitized)
	if markErr := w.markFailed(ctx, sourcePath, sanitized); markErr != nil {
		if errors.Is(markErr, upgradebackfill.ErrAlreadyCompleted) {
			return verifyOutcomeCompleted
		}
		if errors.Is(markErr, upgradebackfill.ErrAlreadyFailed) {
			return verifyOutcomeFailed
		}
		if ctx.Err() != nil {
			return verifyOutcomeCanceled
		}
		log.Printf("[upgrade-backfill] persist failed state paused backfill: %s", sanitizeBackfillErrorMessage(markErr.Error(), sourcePath, w.forbiddenTargetDir))
		_ = w.markPaused(ctx, sourcePath, sanitized)
		return verificationPause(markErr)
	}
	return verifyOutcomeFailed
}

func (w *UpgradeHistoricalBackfillWorker) readTargetColdDaySummaries(ctx context.Context, hotCutoffTimestampMS int64) (map[string]HistoricalColdDaySummary, error) {
	rows, err := w.db.QueryContext(ctx, `select
		strftime('%Y-%m-%d', timestamp_ms / 1000, 'unixepoch') as utc_day,
		count(*),
		coalesce(sum(input_tokens), 0),
		coalesce(sum(output_tokens), 0),
		coalesce(sum(reasoning_tokens), 0),
		coalesce(sum(total_tokens), 0)
		from usage_events
		where timestamp_ms < ?
		group by 1`, hotCutoffTimestampMS)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	summaries := make(map[string]HistoricalColdDaySummary)
	for rows.Next() {
		var day sql.NullString
		var summary HistoricalColdDaySummary
		if err := rows.Scan(
			&day,
			&summary.Count,
			&summary.InputTokens,
			&summary.OutputTokens,
			&summary.ReasoningTokens,
			&summary.TotalTokens,
		); err != nil {
			return nil, err
		}
		summary.Day = day.String
		summaries[summary.Day] = summary
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return summaries, nil
}

func compareColdDaySummaries(sourceSummaries, targetSummaries map[string]HistoricalColdDaySummary) error {
	if len(sourceSummaries) == 0 {
		return nil
	}
	days := make([]string, 0, len(sourceSummaries))
	for day := range sourceSummaries {
		days = append(days, day)
	}
	sort.Strings(days)

	for _, day := range days {
		src := sourceSummaries[day]
		if src.Count <= 0 {
			continue
		}
		tgt, ok := targetSummaries[day]
		if !ok {
			return fmt.Errorf("missing target cold day summary for %s (source count=%d)", day, src.Count)
		}
		if tgt.Count < src.Count ||
			tgt.InputTokens < src.InputTokens ||
			tgt.OutputTokens < src.OutputTokens ||
			tgt.ReasoningTokens < src.ReasoningTokens ||
			tgt.TotalTokens < src.TotalTokens {
			return fmt.Errorf(
				"cold day summary mismatch for %s: source=(count=%d in=%d out=%d reason=%d total=%d) target=(count=%d in=%d out=%d reason=%d total=%d)",
				day,
				src.Count, src.InputTokens, src.OutputTokens, src.ReasoningTokens, src.TotalTokens,
				tgt.Count, tgt.InputTokens, tgt.OutputTokens, tgt.ReasoningTokens, tgt.TotalTokens,
			)
		}
	}
	return nil
}

func (w *UpgradeHistoricalBackfillWorker) verifyColdHashesPresent(
	ctx context.Context,
	source HistoricalBackfillSource,
	maxID int64,
	hotCutoffTimestampMS int64,
) error {
	if maxID <= 0 {
		return nil
	}
	hashReader, hasHashReader := source.(historicalColdHashReader)
	var afterID int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var batchHashes []string
		var nextAfterID int64
		if hasHashReader {
			hashRows, err := hashReader.ReadColdHashBatch(ctx, afterID, maxID, hotCutoffTimestampMS, historicalBackfillVerifyBatchSize)
			if err != nil {
				return err
			}
			if len(hashRows) == 0 {
				return nil
			}
			batchHashes = make([]string, len(hashRows))
			for i, item := range hashRows {
				if strings.TrimSpace(item.EventHash) == "" {
					return fmt.Errorf("historical backfill source row %d has an empty event_hash", item.ID)
				}
				batchHashes[i] = item.EventHash
			}
			nextAfterID = hashRows[len(hashRows)-1].ID
		} else {
			rows, err := source.ReadBatch(ctx, afterID, maxID, hotCutoffTimestampMS, historicalBackfillVerifyBatchSize)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return nil
			}
			batchHashes = make([]string, len(rows))
			for i, item := range rows {
				if strings.TrimSpace(item.EventHash) == "" {
					return fmt.Errorf("historical backfill source row %d has an empty event_hash", item.ID)
				}
				batchHashes[i] = item.EventHash
			}
			nextAfterID = rows[len(rows)-1].ID
		}
		if nextAfterID <= afterID {
			return fmt.Errorf("historical backfill verification cursor did not advance (next_id=%d after_id=%d)", nextAfterID, afterID)
		}

		if err := w.checkLedgerContainsHashes(ctx, batchHashes); err != nil {
			return err
		}
		afterID = nextAfterID
	}
}

func (w *UpgradeHistoricalBackfillWorker) checkLedgerContainsHashes(ctx context.Context, hashes []string) error {
	for start := 0; start < len(hashes); start += historicalBackfillLedgerChunkSize {
		end := min(start+historicalBackfillLedgerChunkSize, len(hashes))
		chunk := hashes[start:end]

		unique := make(map[string]struct{}, len(chunk))
		args := make([]any, 0, len(chunk))
		placeholders := make([]string, 0, len(chunk))
		for _, h := range chunk {
			if _, exists := unique[h]; exists {
				continue
			}
			unique[h] = struct{}{}
			args = append(args, h)
			placeholders = append(placeholders, "?")
		}
		if len(args) == 0 {
			continue
		}

		query := `select event_hash from usage_event_identity_ledger where event_hash in (` + strings.Join(placeholders, ",") + `)`
		rows, err := w.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		foundCount := 0
		for rows.Next() {
			var foundHash string
			if err := rows.Scan(&foundHash); err != nil {
				_ = rows.Close()
				return err
			}
			if _, ok := unique[foundHash]; ok {
				delete(unique, foundHash)
				foundCount++
			}
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			return rowsErr
		}
		if len(unique) > 0 {
			missingCount := len(unique)
			return fmt.Errorf("missing %d cold event hashes from usage_event_identity_ledger (matched=%d)", missingCount, foundCount)
		}
	}
	return nil
}

func prepareHistoricalBackfillRows(rows []HistoricalBackfillRow) ([]HistoricalBackfillRow, error) {
	out := make([]HistoricalBackfillRow, len(rows))
	copy(out, rows)
	for i := range out {
		row := &out[i]
		if strings.TrimSpace(row.EventHash) == "" {
			return nil, fmt.Errorf("historical backfill source row %d has an empty event_hash", row.ID)
		}
		in := upgradebackfill.UsageEventNormalizationInput{
			TimestampMS:                   row.TimestampMS,
			Provider:                      row.Provider,
			ExecutorType:                  row.ExecutorType,
			Model:                         row.Model,
			AuthType:                      row.AuthType,
			AuthProviderSnapshot:          row.AuthProviderSnapshot,
			RequestedModel:                row.RequestedModel,
			ResolvedModel:                 row.ResolvedModel,
			ServiceTier:                   row.ServiceTier,
			RequestServiceTier:            row.RequestServiceTier,
			ResponseServiceTier:           row.ResponseServiceTier,
			CacheInputMode:                row.CacheInputMode,
			InputTokens:                   row.InputTokens,
			OutputTokens:                  row.OutputTokens,
			ReasoningTokens:               row.ReasoningTokens,
			CachedTokens:                  row.CachedTokens,
			CacheTokens:                   row.CacheTokens,
			CacheReadTokens:               row.CacheReadTokens,
			CacheCreationTokens:           row.CacheCreationTokens,
			TotalTokens:                   row.TotalTokens,
			RawJSON:                       row.RawJSON,
			NormalizedUncachedInputTokens: row.NormalizedUncachedInput,
			NormalizedTotalInputTokens:    row.NormalizedTotalInput,
			NormalizedCacheReadTokens:     row.NormalizedCacheRead,
			NormalizedCacheCreationTokens: row.NormalizedCacheCreation,
			ResponseMetadataJSON:          row.ResponseMetadataJSON,
			HeaderQuotaRecoverAtMS:        row.HeaderQuotaRecoverAtMS,
			HeaderQuotaUsedPercent:        row.HeaderQuotaUsedPercent,
			HeaderQuotaPlanType:           row.HeaderQuotaPlanType,
			HeaderErrorKind:               row.HeaderErrorKind,
			HeaderErrorCode:               row.HeaderErrorCode,
			HeaderTraceID:                 row.HeaderTraceID,
		}
		upgradebackfill.NormalizeUsageEventFields(&in)
		row.ServiceTier = in.ServiceTier
		row.RequestServiceTier = in.RequestServiceTier
		row.CacheInputMode = in.CacheInputMode
		row.NormalizedUncachedInput = in.NormalizedUncachedInputTokens
		row.NormalizedTotalInput = in.NormalizedTotalInputTokens
		row.NormalizedCacheRead = in.NormalizedCacheReadTokens
		row.NormalizedCacheCreation = in.NormalizedCacheCreationTokens
		row.TotalTokens = in.TotalTokens
		row.ResponseMetadataJSON = in.ResponseMetadataJSON
		row.HeaderQuotaRecoverAtMS = in.HeaderQuotaRecoverAtMS
		row.HeaderQuotaUsedPercent = in.HeaderQuotaUsedPercent
		row.HeaderQuotaPlanType = in.HeaderQuotaPlanType
		row.HeaderErrorKind = in.HeaderErrorKind
		row.HeaderErrorCode = in.HeaderErrorCode
		row.HeaderTraceID = in.HeaderTraceID
	}
	return out, nil
}

func (w *UpgradeHistoricalBackfillWorker) commitBackfillBatchWithRetry(
	ctx context.Context,
	rows []HistoricalBackfillRow,
	lastSourceID int64,
) (int64, error) {
	var insertedDelta int64
	err := w.runBackgroundWriteWithRetry(ctx, func() error {
		n, txErr := w.commitBackfillBatchTx(ctx, rows, lastSourceID)
		insertedDelta = n
		return txErr
	})
	return insertedDelta, err
}

func (w *UpgradeHistoricalBackfillWorker) commitBackfillBatchTx(
	ctx context.Context,
	rows []HistoricalBackfillRow,
	lastSourceID int64,
) (int64, error) {
	for _, row := range rows {
		if strings.TrimSpace(row.EventHash) == "" {
			return 0, fmt.Errorf("historical backfill source row %d has an empty event_hash", row.ID)
		}
	}

	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	ledgerStmt, err := tx.PrepareContext(ctx, `insert or ignore into usage_event_identity_ledger (
		event_hash, raw_event_id, timestamp_ms, bucket_ms,
		aggregate_schema_version, aggregate_structure_revision,
		first_seen_at_ms, updated_at_ms
	) values (?, null, ?, ?, 0, '', ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = ledgerStmt.Close() }()

	insertEventStmt, err := tx.PrepareContext(ctx, `insert or ignore into usage_events (
		request_id, event_hash, timestamp_ms, timestamp, provider, executor_type, model, endpoint,
		method, path, client_ip, x_forwarded_for, user_agent, auth_type, auth_index, source,
		source_hash, api_key_hash, account_snapshot, auth_label_snapshot, auth_file_snapshot,
		auth_provider_snapshot, auth_account_id_snapshot, auth_project_id_snapshot, auth_snapshot_at_ms,
		requested_model, resolved_model, reasoning_effort, service_tier, request_service_tier,
		response_service_tier, cache_input_mode, input_tokens, output_tokens, reasoning_tokens,
		cached_tokens, cache_tokens, cache_read_tokens, cache_creation_tokens,
		normalized_uncached_input_tokens, normalized_total_input_tokens,
		normalized_cache_read_tokens, normalized_cache_creation_tokens,
		total_tokens, latency_ms, ttft_ms, failed, fail_status_code, fail_summary,
		response_metadata_json, header_quota_recover_at_ms, header_quota_used_percent,
		header_quota_plan_type, header_error_kind, header_error_code, header_trace_id,
		fail_body, raw_json, response_model, session_id, parent_session_id,
		access_token_sha256, generate, stream, created_at_ms
	) values (
		?, ?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?,
		?, ?,
		?, ?,
		?, ?, ?, ?, ?, ?,
		?, ?, ?,
		?, ?, ?, ?,
		?, ?, ?, ?, ?,
		?, ?, ?, ?
	)`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = insertEventStmt.Close() }()

	updateLedgerStmt, err := tx.PrepareContext(ctx, `update usage_event_identity_ledger
		set raw_event_id = ?
		where event_hash = ?`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = updateLedgerStmt.Close() }()

	lookupExistingEventStmt, err := tx.PrepareContext(ctx, `select id, timestamp_ms, created_at_ms
		from usage_events
		where event_hash = ?`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = lookupExistingEventStmt.Close() }()

	attachExistingLedgerStmt, err := tx.PrepareContext(ctx, `update usage_event_identity_ledger set
		raw_event_id = ?,
		timestamp_ms = ?,
		bucket_ms = ?,
		first_seen_at_ms = coalesce(?, first_seen_at_ms),
		updated_at_ms = ?
		where event_hash = ?`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = attachExistingLedgerStmt.Close() }()

	nowMS := time.Now().UnixMilli()
	if nowMS <= 0 {
		nowMS = 1
	}

	var insertedDelta, skippedDelta int64
	for _, row := range rows {
		bucketMS := backfillBucketMS(row.TimestampMS)
		firstSeen := row.CreatedAtMS
		if firstSeen <= 0 {
			firstSeen = nowMS
		}
		ledgerRes, execErr := ledgerStmt.ExecContext(ctx, row.EventHash, row.TimestampMS, bucketMS, firstSeen, nowMS)
		if execErr != nil {
			return 0, execErr
		}
		claimed, rowsErr := ledgerRes.RowsAffected()
		if rowsErr != nil {
			return 0, rowsErr
		}
		if claimed == 0 {
			skippedDelta++
			continue
		}

		createdAtMS := row.CreatedAtMS
		if createdAtMS <= 0 {
			if row.TimestampMS > 0 {
				createdAtMS = row.TimestampMS
			} else {
				createdAtMS = nowMS
			}
		}

		eventRes, execErr := insertEventStmt.ExecContext(
			ctx,
			nullEmptySQLString(row.RequestID),
			row.EventHash,
			row.TimestampMS,
			row.Timestamp,
			nullEmptySQLString(row.Provider),
			nullEmptySQLString(row.ExecutorType),
			row.Model,
			nullEmptySQLString(row.Endpoint),
			nullEmptySQLString(row.Method),
			nullEmptySQLString(row.Path),
			nullEmptySQLString(row.ClientIP),
			nullEmptySQLString(row.XForwardedFor),
			nullEmptySQLString(row.UserAgent),
			nullEmptySQLString(row.AuthType),
			nullEmptySQLString(row.AuthIndex),
			nullEmptySQLString(row.Source),
			nullEmptySQLString(row.SourceHash),
			nullEmptySQLString(row.APIKeyHash),
			nullEmptySQLString(row.AccountSnapshot),
			nullEmptySQLString(row.AuthLabelSnapshot),
			nullEmptySQLString(row.AuthFileSnapshot),
			nullEmptySQLString(row.AuthProviderSnapshot),
			nullEmptySQLString(row.AuthAccountIDSnapshot),
			nullEmptySQLString(row.AuthProjectIDSnapshot),
			nullPositiveSQLInt64(row.AuthSnapshotAtMS),
			nullEmptySQLString(row.RequestedModel),
			nullEmptySQLString(row.ResolvedModel),
			nullEmptySQLString(row.ReasoningEffort),
			nullEmptySQLString(row.ServiceTier),
			nullEmptySQLString(row.RequestServiceTier),
			nullEmptySQLString(row.ResponseServiceTier),
			nullEmptySQLString(row.CacheInputMode),
			row.InputTokens,
			row.OutputTokens,
			row.ReasoningTokens,
			row.CachedTokens,
			row.CacheTokens,
			row.CacheReadTokens,
			row.CacheCreationTokens,
			row.NormalizedUncachedInput,
			row.NormalizedTotalInput,
			row.NormalizedCacheRead,
			row.NormalizedCacheCreation,
			row.TotalTokens,
			row.LatencyMS,
			row.TTFTMS,
			row.Failed,
			nullPositiveSQLInt64(row.FailStatusCode),
			nullEmptySQLString(row.FailSummary),
			nullEmptySQLString(row.ResponseMetadataJSON),
			nullPositiveSQLInt64(row.HeaderQuotaRecoverAtMS),
			row.HeaderQuotaUsedPercent,
			nullEmptySQLString(row.HeaderQuotaPlanType),
			nullEmptySQLString(row.HeaderErrorKind),
			nullEmptySQLString(row.HeaderErrorCode),
			nullEmptySQLString(row.HeaderTraceID),
			nullEmptySQLString(row.FailBody),
			nullEmptySQLString(row.RawJSON),
			nullEmptySQLString(row.ResponseModel),
			nullEmptySQLString(row.SessionID),
			nullEmptySQLString(row.ParentSessionID),
			nullEmptySQLString(row.AccessTokenSHA256),
			row.Generate,
			row.Stream,
			createdAtMS,
		)
		if execErr != nil {
			return 0, execErr
		}
		affected, rowsErr := eventRes.RowsAffected()
		if rowsErr != nil {
			return 0, rowsErr
		}
		if affected > 0 {
			rawEventID, idErr := eventRes.LastInsertId()
			if idErr != nil {
				return 0, idErr
			}
			if _, execErr := updateLedgerStmt.ExecContext(ctx, rawEventID, row.EventHash); execErr != nil {
				return 0, execErr
			}
			insertedDelta++
		} else {
			var (
				existingID          int64
				existingTimestampMS int64
				existingCreatedAtMS int64
			)
			if scanErr := lookupExistingEventStmt.QueryRowContext(ctx, row.EventHash).Scan(
				&existingID,
				&existingTimestampMS,
				&existingCreatedAtMS,
			); scanErr != nil {
				return 0, scanErr
			}
			var existingFirstSeen any
			if existingCreatedAtMS > 0 {
				existingFirstSeen = existingCreatedAtMS
			}
			if _, execErr := attachExistingLedgerStmt.ExecContext(
				ctx,
				existingID,
				existingTimestampMS,
				backfillBucketMS(existingTimestampMS),
				existingFirstSeen,
				nowMS,
				row.EventHash,
			); execErr != nil {
				return 0, execErr
			}
			skippedDelta++
		}
	}

	if err := upgradebackfill.AdvanceBatchTx(ctx, tx, lastSourceID, insertedDelta, skippedDelta, nowMS); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return insertedDelta, nil
}

func (w *UpgradeHistoricalBackfillWorker) markRunning(ctx context.Context) error {
	return w.runBackgroundWriteWithRetry(ctx, func() error {
		return w.repo.MarkRunning(ctx, positiveNowMS())
	})
}

func (w *UpgradeHistoricalBackfillWorker) markPaused(ctx context.Context, sourcePath, lastErr string) error {
	sanitized := sanitizeBackfillErrorMessage(lastErr, sourcePath, w.forbiddenTargetDir)
	return w.runBackgroundWriteWithRetry(ctx, func() error {
		return w.repo.MarkPaused(ctx, sanitized, positiveNowMS())
	})
}

func (w *UpgradeHistoricalBackfillWorker) markVerifying(ctx context.Context) error {
	return w.runBackgroundWriteWithRetry(ctx, func() error {
		return w.repo.MarkVerifying(ctx, positiveNowMS())
	})
}

func (w *UpgradeHistoricalBackfillWorker) markCompleted(ctx context.Context) error {
	return w.runBackgroundWriteWithRetry(ctx, func() error {
		nowMS := positiveNowMS()
		return w.repo.MarkCompleted(ctx, nowMS, nowMS)
	})
}

func (w *UpgradeHistoricalBackfillWorker) markFailed(ctx context.Context, sourcePath, lastErr string) error {
	sanitized := sanitizeBackfillErrorMessage(lastErr, sourcePath, w.forbiddenTargetDir)
	return w.runBackgroundWriteWithRetry(ctx, func() error {
		return w.repo.MarkFailed(ctx, sanitized, positiveNowMS())
	})
}

func (w *UpgradeHistoricalBackfillWorker) runBackgroundWriteWithRetry(ctx context.Context, fn func() error) error {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		done, blocked := middleware.BeginBackgroundMutation()
		if blocked {
			waitDelay := min(w.batchInterval, 200*time.Millisecond)
			if waitDelay <= 0 {
				waitDelay = 50 * time.Millisecond
			}
			if !waitForContextDelay(ctx, waitDelay) {
				return ctx.Err()
			}
			continue
		}

		err := func() error {
			defer done()
			return fn()
		}()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attempt++
		if !sqliteutil.IsBusyError(err) || attempt >= historicalBackfillBusyMaxAttempts {
			return err
		}

		backoff := (25 * time.Millisecond) << (attempt - 1)
		jitter := time.Duration(rand.Int64N(int64(25 * time.Millisecond)))
		if !waitForContextDelay(ctx, backoff+jitter) {
			return ctx.Err()
		}
	}
}

func waitForContextDelay(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx == nil || ctx.Err() == nil
	}
	if ctx == nil {
		time.Sleep(d)
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func positiveNowMS() int64 {
	nowMS := time.Now().UnixMilli()
	if nowMS <= 0 {
		return 1
	}
	return nowMS
}

func backfillBucketMS(timestampMS int64) int64 {
	const hourMS = int64(60 * 60 * 1000)
	rem := timestampMS % hourMS
	if rem < 0 {
		rem += hourMS
	}
	return timestampMS - rem
}

func nullEmptySQLString(v sql.NullString) any {
	if !v.Valid || v.String == "" {
		return nil
	}
	return v.String
}

func nullPositiveSQLInt64(v sql.NullInt64) any {
	if !v.Valid || v.Int64 <= 0 {
		return nil
	}
	return v.Int64
}

var (
	backfillUnixHostPathPattern    = regexp.MustCompile(`(^|[\s'"(=:\[,;])/(?:[^\s'"<>|:,;)\]/]+/)+[^\s'"<>|:,;)\]]*`)
	backfillWindowsHostPathPattern = regexp.MustCompile(`(^|[\s'"(=:\[,;])[A-Za-z]:[\\/][^\s'"<>|:,;)\]]+`)
)

func redactOSError(err error) error {
	if err == nil {
		return nil
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && pathErr.Err != nil {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) && linkErr.Err != nil {
		return linkErr.Err
	}
	return err
}

// SanitizeBackfillErrorMessage redacts known source, target, socket, and generic
// host filesystem paths from error messages returned by backfill components.
func SanitizeBackfillErrorMessage(lastErr string, redactPaths ...string) string {
	return sanitizeBackfillErrorMessage(lastErr, redactPaths...)
}

func sanitizeBackfillErrorMessage(lastErr string, redactPaths ...string) string {
	redacted := strings.TrimSpace(lastErr)
	if redacted == "" {
		return ""
	}
	candidates := make([]string, 0, len(redactPaths)*8)
	seen := make(map[string]struct{}, len(redactPaths)*8)
	addCandidate := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == "/" || p == string(filepath.Separator) {
			return
		}
		if vol := filepath.VolumeName(p); vol != "" && (p == vol || p == vol+string(filepath.Separator) || p == vol+"/") {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		candidates = append(candidates, p)
	}
	addVariants := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		cleaned := filepath.Clean(raw)
		for _, v := range []string{raw, cleaned} {
			addCandidate(v)
			addCandidate(filepath.ToSlash(v))
			if dir := filepath.Dir(v); dir != v {
				addCandidate(dir)
				addCandidate(filepath.ToSlash(dir))
			}
		}
		if abs, err := filepath.Abs(raw); err == nil {
			abs = filepath.Clean(abs)
			addCandidate(abs)
			addCandidate(filepath.ToSlash(abs))
			addCandidate((&url.URL{Path: filepath.ToSlash(abs)}).EscapedPath())
			if absDir := filepath.Dir(abs); absDir != abs {
				addCandidate(absDir)
				addCandidate(filepath.ToSlash(absDir))
				addCandidate((&url.URL{Path: filepath.ToSlash(absDir)}).EscapedPath())
				if evalDir, evalDirErr := filepath.EvalSymlinks(absDir); evalDirErr == nil {
					evalDir = filepath.Clean(evalDir)
					addCandidate(evalDir)
					addCandidate(filepath.ToSlash(evalDir))
					evalJoined := filepath.Join(evalDir, filepath.Base(abs))
					addCandidate(evalJoined)
					addCandidate(filepath.ToSlash(evalJoined))
				}
			}
		}
		if eval, err := filepath.EvalSymlinks(raw); err == nil {
			eval = filepath.Clean(eval)
			addCandidate(eval)
			addCandidate(filepath.ToSlash(eval))
			if evalDir := filepath.Dir(eval); evalDir != eval {
				addCandidate(evalDir)
				addCandidate(filepath.ToSlash(evalDir))
			}
		}
	}
	for _, p := range redactPaths {
		addVariants(p)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if len(candidates[i]) != len(candidates[j]) {
			return len(candidates[i]) > len(candidates[j])
		}
		return candidates[i] < candidates[j]
	})
	for _, candidate := range candidates {
		redacted = strings.ReplaceAll(redacted, candidate, "<source>")
	}
	redacted = backfillWindowsHostPathPattern.ReplaceAllString(redacted, "${1}<source>")
	redacted = backfillUnixHostPathPattern.ReplaceAllString(redacted, "${1}<source>")
	return redacted
}
