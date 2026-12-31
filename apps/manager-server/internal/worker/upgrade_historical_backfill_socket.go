package worker

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// BackfillReaderHealthPath probes liveness of the backfill-reader UDS server.
	BackfillReaderHealthPath = "/healthz"
	// BackfillReaderOpenPath opens and validates the pinned source SQLite file.
	BackfillReaderOpenPath = "/v1/open"
	// BackfillReaderReadBatchPath reads one ordered batch of cold usage_events rows.
	BackfillReaderReadBatchPath = "/v1/read-batch"
	// BackfillReaderReadColdDaySummariesPath reads UTC-day aggregates of cold rows.
	BackfillReaderReadColdDaySummariesPath = "/v1/read-cold-day-summaries"
	// BackfillReaderReadColdHashBatchPath reads one ordered batch of cold event hashes.
	BackfillReaderReadColdHashBatchPath = "/v1/read-cold-hash-batch"
	// BackfillReaderVerifyFinalIntegrityPath re-verifies the pinned source digest and identity.
	BackfillReaderVerifyFinalIntegrityPath = "/v1/verify-final-integrity"
	// BackfillReaderClosePath closes the active read-only source handle without retiring the server.
	BackfillReaderClosePath = "/v1/close"
	// BackfillReaderRetirePath closes the source handle and triggers clean exit 0 of the server.
	BackfillReaderRetirePath = "/v1/retire"

	// BackfillReaderCodeSourceUnavailable maps to ErrBackfillSourceUnavailable.
	BackfillReaderCodeSourceUnavailable = "source_unavailable"
	// BackfillReaderCodeSourceSidecarPresent maps to ErrBackfillSourceSidecarPresent.
	BackfillReaderCodeSourceSidecarPresent = "source_sidecar_present"
	// BackfillReaderCodeSourceChanged maps to ErrBackfillSourceChanged.
	BackfillReaderCodeSourceChanged = "source_changed"
	// BackfillReaderCodeRowTooLarge maps to ErrBackfillRowTooLarge.
	BackfillReaderCodeRowTooLarge = "row_too_large"
	// BackfillReaderCodeInvalidRequest indicates a malformed or disallowed RPC request.
	BackfillReaderCodeInvalidRequest = "invalid_request"
	// BackfillReaderCodeInternalError indicates an unexpected read error on the source DB.
	BackfillReaderCodeInternalError = "internal_error"

	// BackfillReaderMaxBatchLimit caps per-request batch row counts.
	BackfillReaderMaxBatchLimit = 5000
	// BackfillReaderMaxResponseBytes caps the HTTP response body size accepted by
	// the backfill reader UDS client (128 MiB).
	BackfillReaderMaxResponseBytes = backfillSocketMaxResponseSize

	backfillSocketBaseURL         = "http://backfill-reader"
	backfillSocketDialTimeout     = 5 * time.Second
	backfillSocketFullDBTimeout   = 10 * time.Minute
	backfillSocketBatchTimeout    = 2 * time.Minute
	backfillSocketControlTimeout  = 15 * time.Second
	backfillSocketMaxResponseSize = 128 * 1024 * 1024
)

// BackfillReaderErrorResponse is the JSON error body returned by the backfill-reader server.
type BackfillReaderErrorResponse struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

// BackfillReaderHealthResponse is the JSON body returned by GET /healthz.
type BackfillReaderHealthResponse struct {
	OK bool `json:"ok"`
}

// BackfillReaderOKResponse is the JSON body returned by void success endpoints.
type BackfillReaderOKResponse struct {
	OK bool `json:"ok"`
}

// BackfillReaderOpenRequest is the JSON request body for POST /v1/open.
type BackfillReaderOpenRequest struct {
	ExpectedSHA256 string `json:"expectedSha256"`
}

// BackfillReaderReadBatchRequest is the JSON request body for POST /v1/read-batch.
type BackfillReaderReadBatchRequest struct {
	AfterID           int64 `json:"afterId"`
	MaxID             int64 `json:"maxId"`
	BeforeTimestampMS int64 `json:"beforeTimestampMs"`
	Limit             int   `json:"limit"`
}

// BackfillReaderReadBatchResponse is the JSON response body for POST /v1/read-batch.
type BackfillReaderReadBatchResponse struct {
	Rows []BackfillWireRow `json:"rows"`
}

// BackfillReaderReadColdDaySummariesRequest is the JSON request body for POST /v1/read-cold-day-summaries.
type BackfillReaderReadColdDaySummariesRequest struct {
	MaxID             int64 `json:"maxId"`
	BeforeTimestampMS int64 `json:"beforeTimestampMs"`
}

// BackfillReaderReadColdDaySummariesResponse is the JSON response body for POST /v1/read-cold-day-summaries.
type BackfillReaderReadColdDaySummariesResponse struct {
	Summaries map[string]HistoricalColdDaySummary `json:"summaries"`
}

// BackfillReaderReadColdHashBatchRequest is the JSON request body for POST /v1/read-cold-hash-batch.
type BackfillReaderReadColdHashBatchRequest struct {
	AfterID           int64 `json:"afterId"`
	MaxID             int64 `json:"maxId"`
	BeforeTimestampMS int64 `json:"beforeTimestampMs"`
	Limit             int   `json:"limit"`
}

// BackfillReaderReadColdHashBatchResponse is the JSON response body for POST /v1/read-cold-hash-batch.
type BackfillReaderReadColdHashBatchResponse struct {
	Rows []HistoricalColdHashRow `json:"rows"`
}

// BackfillReaderVerifyFinalIntegrityRequest is the JSON request body for POST /v1/verify-final-integrity.
type BackfillReaderVerifyFinalIntegrityRequest struct {
	ExpectedSHA256 string `json:"expectedSha256"`
}

// BackfillReaderRetireResponse is the JSON response body for POST /v1/retire.
type BackfillReaderRetireResponse struct {
	Retired bool `json:"retired"`
}

// BackfillWireRow is the JSON-serializable transport representation of HistoricalBackfillRow.
type BackfillWireRow struct {
	ID                      int64    `json:"id"`
	RequestID               *string  `json:"requestId,omitempty"`
	EventHash               string   `json:"eventHash"`
	TimestampMS             int64    `json:"timestampMs"`
	Timestamp               string   `json:"timestamp"`
	Provider                *string  `json:"provider,omitempty"`
	ExecutorType            *string  `json:"executorType,omitempty"`
	Model                   string   `json:"model"`
	Endpoint                *string  `json:"endpoint,omitempty"`
	Method                  *string  `json:"method,omitempty"`
	Path                    *string  `json:"path,omitempty"`
	ClientIP                *string  `json:"clientIp,omitempty"`
	XForwardedFor           *string  `json:"xForwardedFor,omitempty"`
	UserAgent               *string  `json:"userAgent,omitempty"`
	AuthType                *string  `json:"authType,omitempty"`
	AuthIndex               *string  `json:"authIndex,omitempty"`
	Source                  *string  `json:"source,omitempty"`
	SourceHash              *string  `json:"sourceHash,omitempty"`
	APIKeyHash              *string  `json:"apiKeyHash,omitempty"`
	AccountSnapshot         *string  `json:"accountSnapshot,omitempty"`
	AuthLabelSnapshot       *string  `json:"authLabelSnapshot,omitempty"`
	AuthFileSnapshot        *string  `json:"authFileSnapshot,omitempty"`
	AuthProviderSnapshot    *string  `json:"authProviderSnapshot,omitempty"`
	AuthAccountIDSnapshot   *string  `json:"authAccountIdSnapshot,omitempty"`
	AuthProjectIDSnapshot   *string  `json:"authProjectIdSnapshot,omitempty"`
	AuthSnapshotAtMS        *int64   `json:"authSnapshotAtMs,omitempty"`
	RequestedModel          *string  `json:"requestedModel,omitempty"`
	ResolvedModel           *string  `json:"resolvedModel,omitempty"`
	ReasoningEffort         *string  `json:"reasoningEffort,omitempty"`
	ServiceTier             *string  `json:"serviceTier,omitempty"`
	RequestServiceTier      *string  `json:"requestServiceTier,omitempty"`
	ResponseServiceTier     *string  `json:"responseServiceTier,omitempty"`
	CacheInputMode          *string  `json:"cacheInputMode,omitempty"`
	InputTokens             int64    `json:"inputTokens"`
	OutputTokens            int64    `json:"outputTokens"`
	ReasoningTokens         int64    `json:"reasoningTokens"`
	CachedTokens            int64    `json:"cachedTokens"`
	CacheTokens             int64    `json:"cacheTokens"`
	CacheReadTokens         int64    `json:"cacheReadTokens"`
	CacheCreationTokens     int64    `json:"cacheCreationTokens"`
	NormalizedUncachedInput *int64   `json:"normalizedUncachedInput,omitempty"`
	NormalizedTotalInput    *int64   `json:"normalizedTotalInput,omitempty"`
	NormalizedCacheRead     *int64   `json:"normalizedCacheRead,omitempty"`
	NormalizedCacheCreation *int64   `json:"normalizedCacheCreation,omitempty"`
	TotalTokens             int64    `json:"totalTokens"`
	LatencyMS               *int64   `json:"latencyMs,omitempty"`
	TTFTMS                  *int64   `json:"ttftMs,omitempty"`
	Failed                  int64    `json:"failed"`
	FailStatusCode          *int64   `json:"failStatusCode,omitempty"`
	FailSummary             *string  `json:"failSummary,omitempty"`
	ResponseMetadataJSON    *string  `json:"responseMetadataJson,omitempty"`
	HeaderQuotaRecoverAtMS  *int64   `json:"headerQuotaRecoverAtMs,omitempty"`
	HeaderQuotaUsedPercent  *float64 `json:"headerQuotaUsedPercent,omitempty"`
	HeaderQuotaPlanType     *string  `json:"headerQuotaPlanType,omitempty"`
	HeaderErrorKind         *string  `json:"headerErrorKind,omitempty"`
	HeaderErrorCode         *string  `json:"headerErrorCode,omitempty"`
	HeaderTraceID           *string  `json:"headerTraceId,omitempty"`
	FailBody                *string  `json:"failBody,omitempty"`
	RawJSON                 *string  `json:"rawJson,omitempty"`
	ResponseModel           *string  `json:"responseModel,omitempty"`
	SessionID               *string  `json:"sessionId,omitempty"`
	ParentSessionID         *string  `json:"parentSessionId,omitempty"`
	AccessTokenSHA256       *string  `json:"accessTokenSha256,omitempty"`
	Generate                *int64   `json:"generate,omitempty"`
	Stream                  *int64   `json:"stream,omitempty"`
	CreatedAtMS             int64    `json:"createdAtMs"`
}

// EncodeHistoricalBackfillRow converts a HistoricalBackfillRow into its JSON wire format.
func EncodeHistoricalBackfillRow(row HistoricalBackfillRow) BackfillWireRow {
	return BackfillWireRow{
		ID:                      row.ID,
		RequestID:               nullStringToPtr(row.RequestID),
		EventHash:               row.EventHash,
		TimestampMS:             row.TimestampMS,
		Timestamp:               row.Timestamp,
		Provider:                nullStringToPtr(row.Provider),
		ExecutorType:            nullStringToPtr(row.ExecutorType),
		Model:                   row.Model,
		Endpoint:                nullStringToPtr(row.Endpoint),
		Method:                  nullStringToPtr(row.Method),
		Path:                    nullStringToPtr(row.Path),
		ClientIP:                nullStringToPtr(row.ClientIP),
		XForwardedFor:           nullStringToPtr(row.XForwardedFor),
		UserAgent:               nullStringToPtr(row.UserAgent),
		AuthType:                nullStringToPtr(row.AuthType),
		AuthIndex:               nullStringToPtr(row.AuthIndex),
		Source:                  nullStringToPtr(row.Source),
		SourceHash:              nullStringToPtr(row.SourceHash),
		APIKeyHash:              nullStringToPtr(row.APIKeyHash),
		AccountSnapshot:         nullStringToPtr(row.AccountSnapshot),
		AuthLabelSnapshot:       nullStringToPtr(row.AuthLabelSnapshot),
		AuthFileSnapshot:        nullStringToPtr(row.AuthFileSnapshot),
		AuthProviderSnapshot:    nullStringToPtr(row.AuthProviderSnapshot),
		AuthAccountIDSnapshot:   nullStringToPtr(row.AuthAccountIDSnapshot),
		AuthProjectIDSnapshot:   nullStringToPtr(row.AuthProjectIDSnapshot),
		AuthSnapshotAtMS:        nullInt64ToPtr(row.AuthSnapshotAtMS),
		RequestedModel:          nullStringToPtr(row.RequestedModel),
		ResolvedModel:           nullStringToPtr(row.ResolvedModel),
		ReasoningEffort:         nullStringToPtr(row.ReasoningEffort),
		ServiceTier:             nullStringToPtr(row.ServiceTier),
		RequestServiceTier:      nullStringToPtr(row.RequestServiceTier),
		ResponseServiceTier:     nullStringToPtr(row.ResponseServiceTier),
		CacheInputMode:          nullStringToPtr(row.CacheInputMode),
		InputTokens:             row.InputTokens,
		OutputTokens:            row.OutputTokens,
		ReasoningTokens:         row.ReasoningTokens,
		CachedTokens:            row.CachedTokens,
		CacheTokens:             row.CacheTokens,
		CacheReadTokens:         row.CacheReadTokens,
		CacheCreationTokens:     row.CacheCreationTokens,
		NormalizedUncachedInput: nullInt64ToPtr(row.NormalizedUncachedInput),
		NormalizedTotalInput:    nullInt64ToPtr(row.NormalizedTotalInput),
		NormalizedCacheRead:     nullInt64ToPtr(row.NormalizedCacheRead),
		NormalizedCacheCreation: nullInt64ToPtr(row.NormalizedCacheCreation),
		TotalTokens:             row.TotalTokens,
		LatencyMS:               nullInt64ToPtr(row.LatencyMS),
		TTFTMS:                  nullInt64ToPtr(row.TTFTMS),
		Failed:                  row.Failed,
		FailStatusCode:          nullInt64ToPtr(row.FailStatusCode),
		FailSummary:             nullStringToPtr(row.FailSummary),
		ResponseMetadataJSON:    nullStringToPtr(row.ResponseMetadataJSON),
		HeaderQuotaRecoverAtMS:  nullInt64ToPtr(row.HeaderQuotaRecoverAtMS),
		HeaderQuotaUsedPercent:  nullFloat64ToPtr(row.HeaderQuotaUsedPercent),
		HeaderQuotaPlanType:     nullStringToPtr(row.HeaderQuotaPlanType),
		HeaderErrorKind:         nullStringToPtr(row.HeaderErrorKind),
		HeaderErrorCode:         nullStringToPtr(row.HeaderErrorCode),
		HeaderTraceID:           nullStringToPtr(row.HeaderTraceID),
		FailBody:                nullStringToPtr(row.FailBody),
		RawJSON:                 nullStringToPtr(row.RawJSON),
		ResponseModel:           nullStringToPtr(row.ResponseModel),
		SessionID:               nullStringToPtr(row.SessionID),
		ParentSessionID:         nullStringToPtr(row.ParentSessionID),
		AccessTokenSHA256:       nullStringToPtr(row.AccessTokenSHA256),
		Generate:                nullInt64ToPtr(row.Generate),
		Stream:                  nullInt64ToPtr(row.Stream),
		CreatedAtMS:             row.CreatedAtMS,
	}
}

// DecodeHistoricalBackfillRow converts a JSON wire row back into HistoricalBackfillRow.
func DecodeHistoricalBackfillRow(row BackfillWireRow) HistoricalBackfillRow {
	return HistoricalBackfillRow{
		ID:                      row.ID,
		RequestID:               ptrToNullString(row.RequestID),
		EventHash:               row.EventHash,
		TimestampMS:             row.TimestampMS,
		Timestamp:               row.Timestamp,
		Provider:                ptrToNullString(row.Provider),
		ExecutorType:            ptrToNullString(row.ExecutorType),
		Model:                   row.Model,
		Endpoint:                ptrToNullString(row.Endpoint),
		Method:                  ptrToNullString(row.Method),
		Path:                    ptrToNullString(row.Path),
		ClientIP:                ptrToNullString(row.ClientIP),
		XForwardedFor:           ptrToNullString(row.XForwardedFor),
		UserAgent:               ptrToNullString(row.UserAgent),
		AuthType:                ptrToNullString(row.AuthType),
		AuthIndex:               ptrToNullString(row.AuthIndex),
		Source:                  ptrToNullString(row.Source),
		SourceHash:              ptrToNullString(row.SourceHash),
		APIKeyHash:              ptrToNullString(row.APIKeyHash),
		AccountSnapshot:         ptrToNullString(row.AccountSnapshot),
		AuthLabelSnapshot:       ptrToNullString(row.AuthLabelSnapshot),
		AuthFileSnapshot:        ptrToNullString(row.AuthFileSnapshot),
		AuthProviderSnapshot:    ptrToNullString(row.AuthProviderSnapshot),
		AuthAccountIDSnapshot:   ptrToNullString(row.AuthAccountIDSnapshot),
		AuthProjectIDSnapshot:   ptrToNullString(row.AuthProjectIDSnapshot),
		AuthSnapshotAtMS:        ptrToNullInt64(row.AuthSnapshotAtMS),
		RequestedModel:          ptrToNullString(row.RequestedModel),
		ResolvedModel:           ptrToNullString(row.ResolvedModel),
		ReasoningEffort:         ptrToNullString(row.ReasoningEffort),
		ServiceTier:             ptrToNullString(row.ServiceTier),
		RequestServiceTier:      ptrToNullString(row.RequestServiceTier),
		ResponseServiceTier:     ptrToNullString(row.ResponseServiceTier),
		CacheInputMode:          ptrToNullString(row.CacheInputMode),
		InputTokens:             row.InputTokens,
		OutputTokens:            row.OutputTokens,
		ReasoningTokens:         row.ReasoningTokens,
		CachedTokens:            row.CachedTokens,
		CacheTokens:             row.CacheTokens,
		CacheReadTokens:         row.CacheReadTokens,
		CacheCreationTokens:     row.CacheCreationTokens,
		NormalizedUncachedInput: ptrToNullInt64(row.NormalizedUncachedInput),
		NormalizedTotalInput:    ptrToNullInt64(row.NormalizedTotalInput),
		NormalizedCacheRead:     ptrToNullInt64(row.NormalizedCacheRead),
		NormalizedCacheCreation: ptrToNullInt64(row.NormalizedCacheCreation),
		TotalTokens:             row.TotalTokens,
		LatencyMS:               ptrToNullInt64(row.LatencyMS),
		TTFTMS:                  ptrToNullInt64(row.TTFTMS),
		Failed:                  row.Failed,
		FailStatusCode:          ptrToNullInt64(row.FailStatusCode),
		FailSummary:             ptrToNullString(row.FailSummary),
		ResponseMetadataJSON:    ptrToNullString(row.ResponseMetadataJSON),
		HeaderQuotaRecoverAtMS:  ptrToNullInt64(row.HeaderQuotaRecoverAtMS),
		HeaderQuotaUsedPercent:  ptrToNullFloat64(row.HeaderQuotaUsedPercent),
		HeaderQuotaPlanType:     ptrToNullString(row.HeaderQuotaPlanType),
		HeaderErrorKind:         ptrToNullString(row.HeaderErrorKind),
		HeaderErrorCode:         ptrToNullString(row.HeaderErrorCode),
		HeaderTraceID:           ptrToNullString(row.HeaderTraceID),
		FailBody:                ptrToNullString(row.FailBody),
		RawJSON:                 ptrToNullString(row.RawJSON),
		ResponseModel:           ptrToNullString(row.ResponseModel),
		SessionID:               ptrToNullString(row.SessionID),
		ParentSessionID:         ptrToNullString(row.ParentSessionID),
		AccessTokenSHA256:       ptrToNullString(row.AccessTokenSHA256),
		Generate:                ptrToNullInt64(row.Generate),
		Stream:                  ptrToNullInt64(row.Stream),
		CreatedAtMS:             row.CreatedAtMS,
	}
}

func nullStringToPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	cp := v.String
	return &cp
}

func ptrToNullString(v *string) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}

func nullInt64ToPtr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	cp := v.Int64
	return &cp
}

func ptrToNullInt64(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func nullFloat64ToPtr(v sql.NullFloat64) *float64 {
	if !v.Valid || math.IsNaN(v.Float64) || math.IsInf(v.Float64, 0) {
		return nil
	}
	cp := v.Float64
	return &cp
}

func ptrToNullFloat64(v *float64) sql.NullFloat64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

var (
	_ HistoricalBackfillSource  = (*SocketReadOnlyBackfillSource)(nil)
	_ historicalColdHashReader  = (*SocketReadOnlyBackfillSource)(nil)
	_ historicalBackfillRetirer = (*SocketReadOnlyBackfillSource)(nil)
)

// SocketReadOnlyBackfillSource reads frozen historical usage_events over a
// local Unix domain socket served by `cpamp upgrade backfill-reader`.
type SocketReadOnlyBackfillSource struct {
	socketPath string
	transport  *http.Transport
	client     *http.Client

	mu      sync.Mutex
	opened  bool
	retired bool
}

// NewSocketReadOnlyBackfillSource constructs an out-of-process UDS client for
// deferred historical backfill reads.
func NewSocketReadOnlyBackfillSource(socketPath string) *SocketReadOnlyBackfillSource {
	cleaned := strings.TrimSpace(socketPath)
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			d.Timeout = backfillSocketDialTimeout
			return d.DialContext(ctx, "unix", cleaned)
		},
		MaxIdleConns:        2,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
	}
	return &SocketReadOnlyBackfillSource{
		socketPath: cleaned,
		transport:  transport,
		client: &http.Client{
			Transport: transport,
		},
	}
}

func (s *SocketReadOnlyBackfillSource) Open(ctx context.Context, expectedSHA256 string) error {
	var resp BackfillReaderOKResponse
	if err := s.postJSON(ctx, backfillSocketFullDBTimeout, BackfillReaderOpenPath, BackfillReaderOpenRequest{
		ExpectedSHA256: expectedSHA256,
	}, &resp); err != nil {
		return err
	}
	s.mu.Lock()
	s.opened = true
	s.mu.Unlock()
	return nil
}

func (s *SocketReadOnlyBackfillSource) ReadBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]HistoricalBackfillRow, error) {
	if maxID <= 0 || afterID >= maxID || limit <= 0 {
		return nil, nil
	}
	var resp BackfillReaderReadBatchResponse
	if err := s.postJSON(ctx, backfillSocketBatchTimeout, BackfillReaderReadBatchPath, BackfillReaderReadBatchRequest{
		AfterID:           afterID,
		MaxID:             maxID,
		BeforeTimestampMS: beforeTimestampMS,
		Limit:             limit,
	}, &resp); err != nil {
		return nil, err
	}
	rows := make([]HistoricalBackfillRow, len(resp.Rows))
	for i, item := range resp.Rows {
		rows[i] = DecodeHistoricalBackfillRow(item)
	}
	return rows, nil
}

func (s *SocketReadOnlyBackfillSource) ReadColdDaySummaries(ctx context.Context, maxID, beforeTimestampMS int64) (map[string]HistoricalColdDaySummary, error) {
	if maxID <= 0 {
		return map[string]HistoricalColdDaySummary{}, nil
	}
	var resp BackfillReaderReadColdDaySummariesResponse
	if err := s.postJSON(ctx, backfillSocketFullDBTimeout, BackfillReaderReadColdDaySummariesPath, BackfillReaderReadColdDaySummariesRequest{
		MaxID:             maxID,
		BeforeTimestampMS: beforeTimestampMS,
	}, &resp); err != nil {
		return nil, err
	}
	if resp.Summaries == nil {
		return map[string]HistoricalColdDaySummary{}, nil
	}
	return resp.Summaries, nil
}

func (s *SocketReadOnlyBackfillSource) ReadColdHashBatch(ctx context.Context, afterID, maxID, beforeTimestampMS int64, limit int) ([]HistoricalColdHashRow, error) {
	if maxID <= 0 || afterID >= maxID || limit <= 0 {
		return nil, nil
	}
	var resp BackfillReaderReadColdHashBatchResponse
	if err := s.postJSON(ctx, backfillSocketBatchTimeout, BackfillReaderReadColdHashBatchPath, BackfillReaderReadColdHashBatchRequest{
		AfterID:           afterID,
		MaxID:             maxID,
		BeforeTimestampMS: beforeTimestampMS,
		Limit:             limit,
	}, &resp); err != nil {
		return nil, err
	}
	return resp.Rows, nil
}

func (s *SocketReadOnlyBackfillSource) VerifyFinalIntegrity(ctx context.Context, expectedSHA256 string) error {
	var resp BackfillReaderOKResponse
	return s.postJSON(ctx, backfillSocketFullDBTimeout, BackfillReaderVerifyFinalIntegrityPath, BackfillReaderVerifyFinalIntegrityRequest{
		ExpectedSHA256: expectedSHA256,
	}, &resp)
}

func (s *SocketReadOnlyBackfillSource) Retire(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var resp BackfillReaderRetireResponse
	err := s.postJSON(ctx, backfillSocketControlTimeout, BackfillReaderRetirePath, struct{}{}, &resp)
	s.mu.Lock()
	if err == nil && resp.Retired {
		s.retired = true
		s.opened = false
	}
	s.mu.Unlock()
	if s.transport != nil {
		s.transport.CloseIdleConnections()
	}
	if err != nil {
		return err
	}
	if !resp.Retired {
		return fmt.Errorf("%w: backfill reader did not confirm retirement", ErrBackfillSourceUnavailable)
	}
	return nil
}

func (s *SocketReadOnlyBackfillSource) Close() error {
	s.mu.Lock()
	shouldCloseRemote := s.opened && !s.retired
	s.opened = false
	s.mu.Unlock()

	var closeErr error
	if shouldCloseRemote {
		ctx, cancel := context.WithTimeout(context.Background(), backfillSocketControlTimeout)
		var resp BackfillReaderOKResponse
		closeErr = s.postJSON(ctx, backfillSocketControlTimeout, BackfillReaderClosePath, struct{}{}, &resp)
		cancel()
	}
	if s.transport != nil {
		s.transport.CloseIdleConnections()
	}
	return closeErr
}

func (s *SocketReadOnlyBackfillSource) postJSON(ctx context.Context, defaultTimeout time.Duration, endpoint string, bodyObj any, out any) error {
	if s == nil || s.socketPath == "" {
		return fmt.Errorf("%w: backfill reader socket path is empty", ErrBackfillSourceUnavailable)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if defaultTimeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}

	rawBody, err := json.Marshal(bodyObj)
	if err != nil {
		return fmt.Errorf("encode backfill reader request: %w", err)
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, backfillSocketBaseURL+endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return fmt.Errorf("%w: build backfill reader request: %s", ErrBackfillSourceUnavailable, sanitizeBackfillErrorMessage(err.Error(), s.socketPath))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: backfill reader transport error: %s", ErrBackfillSourceUnavailable, sanitizeBackfillErrorMessage(err.Error(), s.socketPath))
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, backfillSocketMaxResponseSize+1))
	if readErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: read backfill reader response: %s", ErrBackfillSourceUnavailable, sanitizeBackfillErrorMessage(readErr.Error(), s.socketPath))
	}
	if int64(len(body)) > backfillSocketMaxResponseSize {
		return fmt.Errorf("%w: backfill reader response exceeded size limit", ErrBackfillSourceUnavailable)
	}

	if resp.StatusCode != http.StatusOK {
		return s.decodeServerError(resp.StatusCode, body)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: decode backfill reader response: %s", ErrBackfillSourceUnavailable, sanitizeBackfillErrorMessage(err.Error(), s.socketPath))
	}
	return nil
}

func (s *SocketReadOnlyBackfillSource) decodeServerError(statusCode int, body []byte) error {
	var errResp BackfillReaderErrorResponse
	if err := json.Unmarshal(body, &errResp); err == nil && strings.TrimSpace(errResp.Code) != "" {
		msg := sanitizeBackfillErrorMessage(errResp.Error, s.socketPath)
		if msg == "" {
			msg = fmt.Sprintf("status %d", statusCode)
		}
		switch strings.TrimSpace(errResp.Code) {
		case BackfillReaderCodeSourceUnavailable:
			return fmt.Errorf("%w: %s", ErrBackfillSourceUnavailable, msg)
		case BackfillReaderCodeSourceSidecarPresent:
			return fmt.Errorf("%w: %s", ErrBackfillSourceSidecarPresent, msg)
		case BackfillReaderCodeSourceChanged:
			return fmt.Errorf("%w: %s", ErrBackfillSourceChanged, msg)
		case BackfillReaderCodeRowTooLarge:
			return fmt.Errorf("%w: %s", ErrBackfillRowTooLarge, msg)
		case BackfillReaderCodeInvalidRequest:
			return fmt.Errorf("backfill reader invalid request: %s", msg)
		case BackfillReaderCodeInternalError:
			return fmt.Errorf("backfill reader internal error: %s", msg)
		default:
			return fmt.Errorf("%w: %s", ErrBackfillSourceUnavailable, msg)
		}
	}
	snippet := sanitizeBackfillErrorMessage(string(bytes.TrimSpace(body)), s.socketPath)
	if len(snippet) > 256 {
		snippet = snippet[:256]
	}
	if snippet == "" {
		return fmt.Errorf("%w: backfill reader returned HTTP %d", ErrBackfillSourceUnavailable, statusCode)
	}
	return fmt.Errorf("%w: backfill reader returned HTTP %d: %s", ErrBackfillSourceUnavailable, statusCode, snippet)
}
