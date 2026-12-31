// Package backfillreader serves strictly read-only historical usage_events
// queries for a single launcher-pinned legacy SQLite source file over a local
// Unix domain socket.
package backfillreader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

const (
	maxRequestBodyBytes          = 32 * 1024
	defaultMaxBatchResponseBytes = 64 << 20
)

// Options configures a pinned read-only backfill reader service.
type Options struct {
	SourcePath            string
	SourceSHA256          string
	ForbiddenTargetDir    string
	AllowedSourceRoot     string
	SocketPath            string
	MaxBatchResponseBytes int64
	MaxRowResponseBytes   int64
	OnRetire              func()
}

// Service handles HTTP-over-UDS requests against a single pinned
// LocalReadOnlyBackfillSource. It never opens the active v2 Manager database.
type Service struct {
	sourcePath            string
	sourceSHA256          string
	forbiddenTargetDir    string
	allowedSourceRoot     string
	maxBatchResponseBytes int64
	maxRowResponseBytes   int64
	socketPath            atomic.Pointer[string]

	mu       sync.Mutex
	source   *worker.LocalReadOnlyBackfillSource
	retired  bool
	onRetire func()
}

// New constructs a Service pinned to opts.SourcePath and opts.SourceSHA256.
func New(opts Options) (*Service, error) {
	rawSource := strings.TrimSpace(opts.SourcePath)
	if rawSource == "" || !filepath.IsAbs(rawSource) {
		return nil, errors.New("backfill reader requires an absolute source path")
	}
	cleanedSource := filepath.Clean(rawSource)
	digest := strings.ToLower(strings.TrimSpace(opts.SourceSHA256))
	if !IsLowerHex64(digest) {
		return nil, errors.New("backfill reader requires a 64-character hex source sha256")
	}
	forbiddenDir := strings.TrimSpace(opts.ForbiddenTargetDir)
	if forbiddenDir != "" {
		forbiddenDir = filepath.Clean(forbiddenDir)
	}
	allowedRoot := strings.TrimSpace(opts.AllowedSourceRoot)
	if allowedRoot != "" {
		if !filepath.IsAbs(allowedRoot) {
			return nil, errors.New("backfill reader allowed source root must be an absolute path")
		}
		allowedRoot = filepath.Clean(allowedRoot)
	}
	maxRowBytes := opts.MaxRowResponseBytes
	if maxRowBytes <= 0 || maxRowBytes > worker.BackfillReaderMaxResponseBytes {
		maxRowBytes = worker.BackfillReaderMaxResponseBytes
	}
	maxBatchBytes := opts.MaxBatchResponseBytes
	if maxBatchBytes <= 0 {
		maxBatchBytes = min(defaultMaxBatchResponseBytes, maxRowBytes)
	} else if maxBatchBytes > maxRowBytes {
		maxBatchBytes = maxRowBytes
	}
	svc := &Service{
		sourcePath:            cleanedSource,
		sourceSHA256:          digest,
		forbiddenTargetDir:    forbiddenDir,
		allowedSourceRoot:     allowedRoot,
		maxBatchResponseBytes: maxBatchBytes,
		maxRowResponseBytes:   maxRowBytes,
		source:                worker.NewLocalReadOnlyBackfillSourceWithAllowedRoot(cleanedSource, forbiddenDir, allowedRoot),
		onRetire:              opts.OnRetire,
	}
	svc.SetSocketPath(opts.SocketPath)
	return svc, nil
}

// SetOnRetire registers the shutdown callback invoked after /v1/retire flushes
// its HTTP 200 response.
func (s *Service) SetOnRetire(fn func()) {
	s.mu.Lock()
	s.onRetire = fn
	s.mu.Unlock()
}

// SetSocketPath records the active listener socket path for error redaction.
func (s *Service) SetSocketPath(socketPath string) {
	cleaned := strings.TrimSpace(socketPath)
	s.socketPath.Store(&cleaned)
}

func (s *Service) currentSocketPath() string {
	if ptr := s.socketPath.Load(); ptr != nil {
		return *ptr
	}
	return ""
}

// Retired reports whether /v1/retire has been invoked on this service.
func (s *Service) Retired() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retired
}

// Close releases the underlying read-only SQLite source handle.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.source == nil {
		return nil
	}
	return s.source.Close()
}

// ServeHTTP dispatches backfill-reader RPC endpoints.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case worker.BackfillReaderHealthPath:
		s.handleHealthz(w, r)
	case worker.BackfillReaderOpenPath:
		s.handleOpen(w, r)
	case worker.BackfillReaderReadBatchPath:
		s.handleReadBatch(w, r)
	case worker.BackfillReaderReadColdDaySummariesPath:
		s.handleReadColdDaySummaries(w, r)
	case worker.BackfillReaderReadColdHashBatchPath:
		s.handleReadColdHashBatch(w, r)
	case worker.BackfillReaderVerifyFinalIntegrityPath:
		s.handleVerifyFinalIntegrity(w, r)
	case worker.BackfillReaderClosePath:
		s.handleClose(w, r)
	case worker.BackfillReaderRetirePath:
		s.handleRetire(w, r)
	default:
		s.writeError(w, http.StatusNotFound, worker.BackfillReaderCodeInvalidRequest, "unknown endpoint")
	}
}

func (s *Service) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeError(w, http.StatusMethodNotAllowed, worker.BackfillReaderCodeInvalidRequest, "method not allowed")
		return
	}
	if s.Retired() {
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, "backfill reader retired")
		return
	}
	writeJSON(w, http.StatusOK, worker.BackfillReaderHealthResponse{OK: true})
}

func (s *Service) handleOpen(w http.ResponseWriter, r *http.Request) {
	if !s.requirePost(w, r) {
		return
	}
	var req worker.BackfillReaderOpenRequest
	if !s.decodeStrictJSON(w, r, &req) {
		return
	}
	expected := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))
	if expected == "" {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "expectedSha256 is required")
		return
	}
	if expected != s.sourceSHA256 {
		s.writeError(w, http.StatusConflict, worker.BackfillReaderCodeSourceChanged, "expected source digest does not match pinned backfill source")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, "backfill reader retired")
		return
	}
	if err := s.source.Open(r.Context(), s.sourceSHA256); err != nil {
		s.writeSourceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, worker.BackfillReaderOKResponse{OK: true})
}

func (s *Service) handleReadBatch(w http.ResponseWriter, r *http.Request) {
	if !s.requirePost(w, r) {
		return
	}
	var req worker.BackfillReaderReadBatchRequest
	if !s.decodeStrictJSON(w, r, &req) {
		return
	}
	if req.AfterID < 0 || req.MaxID < 0 {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "afterId and maxId must be non-negative")
		return
	}
	if req.Limit < 1 {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "limit must be at least 1")
		return
	}
	limit := min(req.Limit, worker.BackfillReaderMaxBatchLimit)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, "backfill reader retired")
		return
	}
	rows, err := s.source.ReadBatch(r.Context(), req.AfterID, req.MaxID, req.BeforeTimestampMS, limit)
	if err != nil {
		s.writeSourceError(w, err)
		return
	}
	const (
		batchPrefix = `{"rows":[`
		batchSuffix = "]}\n"
	)
	var buf bytes.Buffer
	buf.WriteString(batchPrefix)
	included := 0
	for _, row := range rows {
		encoded, marshalErr := json.Marshal(worker.EncodeHistoricalBackfillRow(row))
		if marshalErr != nil {
			s.writeError(w, http.StatusInternalServerError, worker.BackfillReaderCodeInternalError, fmt.Sprintf("encode backfill row: %v", marshalErr))
			return
		}
		sepLen := 0
		if included > 0 {
			sepLen = 1
		}
		projected := int64(buf.Len() + sepLen + len(encoded) + len(batchSuffix))
		if included == 0 {
			if projected > s.maxRowResponseBytes {
				s.writeError(w, http.StatusRequestEntityTooLarge, worker.BackfillReaderCodeRowTooLarge, "single backfill row exceeds maximum response size")
				return
			}
		} else if projected > s.maxBatchResponseBytes {
			break
		}
		if included > 0 {
			buf.WriteByte(',')
		}
		buf.Write(encoded)
		included++
	}
	buf.WriteString(batchSuffix)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *Service) handleReadColdDaySummaries(w http.ResponseWriter, r *http.Request) {
	if !s.requirePost(w, r) {
		return
	}
	var req worker.BackfillReaderReadColdDaySummariesRequest
	if !s.decodeStrictJSON(w, r, &req) {
		return
	}
	if req.MaxID < 0 {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "maxId must be non-negative")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, "backfill reader retired")
		return
	}
	summaries, err := s.source.ReadColdDaySummaries(r.Context(), req.MaxID, req.BeforeTimestampMS)
	if err != nil {
		s.writeSourceError(w, err)
		return
	}
	if summaries == nil {
		summaries = map[string]worker.HistoricalColdDaySummary{}
	}
	writeJSON(w, http.StatusOK, worker.BackfillReaderReadColdDaySummariesResponse{Summaries: summaries})
}

func (s *Service) handleReadColdHashBatch(w http.ResponseWriter, r *http.Request) {
	if !s.requirePost(w, r) {
		return
	}
	var req worker.BackfillReaderReadColdHashBatchRequest
	if !s.decodeStrictJSON(w, r, &req) {
		return
	}
	if req.AfterID < 0 || req.MaxID < 0 {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "afterId and maxId must be non-negative")
		return
	}
	if req.Limit < 1 {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "limit must be at least 1")
		return
	}
	limit := min(req.Limit, worker.BackfillReaderMaxBatchLimit)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, "backfill reader retired")
		return
	}
	rows, err := s.source.ReadColdHashBatch(r.Context(), req.AfterID, req.MaxID, req.BeforeTimestampMS, limit)
	if err != nil {
		s.writeSourceError(w, err)
		return
	}
	if rows == nil {
		rows = []worker.HistoricalColdHashRow{}
	}
	writeJSON(w, http.StatusOK, worker.BackfillReaderReadColdHashBatchResponse{Rows: rows})
}

func (s *Service) handleVerifyFinalIntegrity(w http.ResponseWriter, r *http.Request) {
	if !s.requirePost(w, r) {
		return
	}
	var req worker.BackfillReaderVerifyFinalIntegrityRequest
	if !s.decodeStrictJSON(w, r, &req) {
		return
	}
	expected := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256))
	if expected == "" {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "expectedSha256 is required")
		return
	}
	if expected != s.sourceSHA256 {
		s.writeError(w, http.StatusConflict, worker.BackfillReaderCodeSourceChanged, "expected source digest does not match pinned backfill source")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, "backfill reader retired")
		return
	}
	if err := s.source.VerifyFinalIntegrity(r.Context(), s.sourceSHA256); err != nil {
		s.writeSourceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, worker.BackfillReaderOKResponse{OK: true})
}

func (s *Service) handleClose(w http.ResponseWriter, r *http.Request) {
	if !s.requirePost(w, r) {
		return
	}
	if !s.decodeOptionalEmptyJSON(w, r) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.source != nil {
		if err := s.source.Close(); err != nil {
			s.writeSourceError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, worker.BackfillReaderOKResponse{OK: true})
}

func (s *Service) handleRetire(w http.ResponseWriter, r *http.Request) {
	if !s.requirePost(w, r) {
		return
	}
	if !s.decodeOptionalEmptyJSON(w, r) {
		return
	}
	s.mu.Lock()
	s.retired = true
	if s.source != nil {
		_ = s.source.Close()
	}
	onRetire := s.onRetire
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, worker.BackfillReaderRetireResponse{Retired: true})
	_ = http.NewResponseController(w).Flush()
	if onRetire != nil {
		go onRetire()
	}
}

func (s *Service) requirePost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, worker.BackfillReaderCodeInvalidRequest, "method not allowed")
		return false
	}
	return true
}

func (s *Service) decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	raw, err := io.ReadAll(body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeError(w, http.StatusRequestEntityTooLarge, worker.BackfillReaderCodeInvalidRequest, "request body exceeds size limit")
			return false
		}
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, fmt.Sprintf("read request body: %v", err))
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "JSON request body must be an object")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, fmt.Sprintf("invalid JSON request: %v", err))
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "unexpected trailing content in JSON request")
		return false
	}
	return true
}

func (s *Service) decodeOptionalEmptyJSON(w http.ResponseWriter, r *http.Request) bool {
	body := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	raw, err := io.ReadAll(body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeError(w, http.StatusRequestEntityTooLarge, worker.BackfillReaderCodeInvalidRequest, "request body exceeds size limit")
			return false
		}
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, fmt.Sprintf("read request body: %v", err))
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true
	}
	if trimmed[0] != '{' {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "JSON request body must be an empty object")
		return false
	}
	var empty struct{}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&empty); err != nil {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, fmt.Sprintf("invalid JSON request: %v", err))
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		s.writeError(w, http.StatusBadRequest, worker.BackfillReaderCodeInvalidRequest, "unexpected trailing content in JSON request")
		return false
	}
	return true
}

func (s *Service) writeSourceError(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, err.Error())
		return
	}
	switch {
	case errors.Is(err, worker.ErrBackfillSourceChanged):
		s.writeError(w, http.StatusConflict, worker.BackfillReaderCodeSourceChanged, err.Error())
	case errors.Is(err, worker.ErrBackfillSourceSidecarPresent):
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceSidecarPresent, err.Error())
	case errors.Is(err, worker.ErrBackfillSourceUnavailable):
		s.writeError(w, http.StatusServiceUnavailable, worker.BackfillReaderCodeSourceUnavailable, err.Error())
	default:
		s.writeError(w, http.StatusInternalServerError, worker.BackfillReaderCodeInternalError, err.Error())
	}
}

func (s *Service) writeError(w http.ResponseWriter, status int, code, message string) {
	redacted := worker.SanitizeBackfillErrorMessage(message, s.sourcePath, s.forbiddenTargetDir, s.allowedSourceRoot, s.currentSocketPath())
	writeJSON(w, status, worker.BackfillReaderErrorResponse{
		Code:  code,
		Error: redacted,
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
