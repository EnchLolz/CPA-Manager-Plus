package backfillreader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

func createTestFrozenSourceDB(t *testing.T, dir, name string, count int, baseTS int64) (string, string) {
	t.Helper()
	sourcePath := filepath.Join(dir, name)
	db, err := sqliterepo.Open(sourcePath)
	if err != nil {
		t.Fatalf("open source db: %v", err)
	}
	for i := 1; i <= count; i++ {
		ts := baseTS + int64(i)*1000
		tsStr := time.UnixMilli(ts).UTC().Format(time.RFC3339Nano)
		if _, err := db.Exec(`insert into usage_events (
			id, request_id, event_hash, timestamp_ms, timestamp,
			provider, model, input_tokens, output_tokens, reasoning_tokens, total_tokens, created_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			i,
			"req-"+string(rune('a'+(i%26))),
			"hash-"+hex.EncodeToString([]byte{byte(i >> 8), byte(i)})+"-ev",
			ts,
			tsStr,
			"openai",
			"gpt-5",
			10*i,
			5*i,
			2*i,
			17*i,
			ts,
		); err != nil {
			_ = db.Close()
			t.Fatalf("insert source row %d: %v", i, err)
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
	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read source db: %v", err)
	}
	sum := sha256.Sum256(raw)
	return sourcePath, hex.EncodeToString(sum[:])
}

func TestManagerIdentityAndPeerPolicy(t *testing.T) {
	def, err := ParseManagerIdentity("", "")
	if err != nil || def != DefaultManagerIdentity() {
		t.Fatalf("ParseManagerIdentity empty = (%+v, %v), want default", def, err)
	}
	custom, err := ParseManagerIdentity("10002", "10002")
	if err != nil || custom.UID != 10002 || custom.GID != 10002 {
		t.Fatalf("ParseManagerIdentity 10002:10002 = (%+v, %v)", custom, err)
	}
	for _, tc := range [][2]string{
		{"10002", ""},
		{"", "10002"},
		{"-1", "10002"},
		{"abc", "10002"},
		{"10002", "0x10"},
	} {
		if _, err := ParseManagerIdentity(tc[0], tc[1]); err == nil {
			t.Errorf("ParseManagerIdentity(%q, %q) succeeded, want error", tc[0], tc[1])
		}
	}

	if !peerMatchesPolicy(10, 0, 0, custom) {
		t.Fatal("root peer (uid 0) should be permitted")
	}
	if !peerMatchesPolicy(10, 10002, 10002, custom) {
		t.Fatal("exact Manager UID+GID peer should be permitted")
	}
	if peerMatchesPolicy(10, 10002, 10001, custom) {
		t.Fatal("mismatched GID peer must be refused")
	}
	if peerMatchesPolicy(10, 10001, 10002, custom) {
		t.Fatal("mismatched UID peer must be refused")
	}
	if peerMatchesPolicy(0, 0, 0, custom) {
		t.Fatal("non-positive PID must be refused")
	}

	dMode, sMode := socketPermissionsForGID(0)
	if dMode != 0o700 || sMode != 0o600 {
		t.Fatalf("socketPermissionsForGID(0) = (%#o, %#o), want 0700/0600", dMode, sMode)
	}
	dMode, sMode = socketPermissionsForGID(10002)
	if dMode != 0o750 || sMode != 0o660 {
		t.Fatalf("socketPermissionsForGID(10002) = (%#o, %#o), want 0750/0660", dMode, sMode)
	}
}

func TestServiceRequestValidationAndPinnedDigest(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 3, baseTS)

	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// GET /healthz succeeds; POST /healthz rejected.
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, worker.BackfillReaderHealthPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderHealthPath, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz status = %d, want 405", rec.Code)
	}

	// GET on RPC endpoint rejected with 405.
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, worker.BackfillReaderOpenPath, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /v1/open status = %d, want 405", rec.Code)
	}

	// Unknown field (such as caller attempting to pass sourcePath) rejected fail-closed.
	rec = httptest.NewRecorder()
	body := `{"expectedSha256":"` + sha + `","sourcePath":"/etc/passwd"}`
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderOpenPath, strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field /v1/open status = %d, want 400", rec.Code)
	}

	// Oversized request body rejected.
	rec = httptest.NewRecorder()
	oversized := bytes.Repeat([]byte("a"), maxRequestBodyBytes+1024)
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderOpenPath, bytes.NewReader(oversized)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", rec.Code)
	}

	// Mismatched expectedSha256 on /v1/open fails closed with source_changed.
	otherSHA := strings.Repeat("0", 64)
	if otherSHA == sha {
		otherSHA = strings.Repeat("f", 64)
	}
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderOpenPath,
		strings.NewReader(`{"expectedSha256":"`+otherSHA+`"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("mismatched sha /v1/open status = %d, want 409", rec.Code)
	}
	var errBody worker.BackfillReaderErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if errBody.Code != worker.BackfillReaderCodeSourceChanged {
		t.Fatalf("mismatched sha code = %q, want %q", errBody.Code, worker.BackfillReaderCodeSourceChanged)
	}

	// Mismatched expectedSha256 on /v1/verify-final-integrity also fails closed with source_changed.
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderVerifyFinalIntegrityPath,
		strings.NewReader(`{"expectedSha256":"`+otherSHA+`"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("mismatched sha /v1/verify-final-integrity status = %d, want 409", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode verify error body: %v", err)
	}
	if errBody.Code != worker.BackfillReaderCodeSourceChanged {
		t.Fatalf("mismatched verify sha code = %q, want %q", errBody.Code, worker.BackfillReaderCodeSourceChanged)
	}

	// Unknown endpoint returns 404.
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/unknown", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown endpoint status = %d, want 404", rec.Code)
	}

	// Valid open + limit clamping/rejection check.
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderOpenPath,
		strings.NewReader(`{"expectedSha256":"`+sha+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid /v1/open status = %d, body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderReadBatchPath,
		strings.NewReader(`{"afterId":0,"maxId":10,"beforeTimestampMs":`+`9999999999999`+`,"limit":0}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 /v1/read-batch status = %d, want 400", rec.Code)
	}

	// Close succeeds cleanly.
	rec = httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderClosePath, strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/close status = %d, want 200", rec.Code)
	}
	_ = context.Background()
}

func TestServiceConcurrentSetSocketPathAndWriteErrorRaceFree(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)

	svc, err := New(Options{
		SourcePath:         sourcePath,
		SourceSHA256:       sha,
		ForbiddenTargetDir: targetDir,
		SocketPath:         "/run/cpamp-backfill/initial.sock",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	if svc.Retired() {
		t.Fatal("expected Retired() == false before /v1/retire")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 200 {
			if i%2 == 0 {
				svc.SetSocketPath("/run/cpamp-backfill/reader-a.sock")
			} else {
				svc.SetSocketPath("/run/cpamp-backfill/reader-b.sock")
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			rec := httptest.NewRecorder()
			svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/unknown", nil))
			if rec.Code != http.StatusNotFound {
				t.Errorf("unexpected status %d", rec.Code)
			}
		}
	}()
	wg.Wait()

	// Verify Retired() flips to true only after /v1/retire.
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderRetirePath, strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/retire status = %d, want 200", rec.Code)
	}
	if !svc.Retired() {
		t.Fatal("expected Retired() == true after /v1/retire")
	}
}

func TestServiceCloseAndRetireRejectNullAndNonObjectBodies(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)

	for _, endpoint := range []string{worker.BackfillReaderClosePath, worker.BackfillReaderRetirePath} {
		for _, badBody := range []string{"null", "[]", "123", `"ok"`, `{"extra":true}`, `{}{}`} {
			t.Run(endpoint+" rejects "+badBody, func(t *testing.T) {
				svc, err := New(Options{
					SourcePath:         sourcePath,
					SourceSHA256:       sha,
					ForbiddenTargetDir: targetDir,
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				t.Cleanup(func() { _ = svc.Close() })

				rec := httptest.NewRecorder()
				svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(badBody)))
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("POST %s body=%s status = %d, want 400 (resp=%s)", endpoint, badBody, rec.Code, rec.Body.String())
				}
				if endpoint == worker.BackfillReaderRetirePath && svc.Retired() {
					t.Fatalf("POST %s with invalid body %s must not retire service", endpoint, badBody)
				}
			})
		}

		for _, okBody := range []string{"", "   ", "{}", " { } "} {
			t.Run(endpoint+" accepts valid empty body", func(t *testing.T) {
				svc, err := New(Options{
					SourcePath:         sourcePath,
					SourceSHA256:       sha,
					ForbiddenTargetDir: targetDir,
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				t.Cleanup(func() { _ = svc.Close() })

				rec := httptest.NewRecorder()
				svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(okBody)))
				if rec.Code != http.StatusOK {
					t.Fatalf("POST %s body=%q status = %d, want 200 (resp=%s)", endpoint, okBody, rec.Code, rec.Body.String())
				}
			})
		}
	}
}

func TestServiceReadBatchByteBudgetAndSingleRowLimit(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "usage.sqlite")
	db, err := sqliterepo.Open(sourcePath)
	if err != nil {
		t.Fatalf("open source db: %v", err)
	}
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	payload := strings.Repeat("x", 1500)
	for i := 1; i <= 5; i++ {
		ts := baseTS + int64(i)*1000
		if _, err := db.Exec(`insert into usage_events (
			id, event_hash, timestamp_ms, timestamp, model, raw_json, total_tokens, created_at_ms
		) values (?, ?, ?, ?, ?, ?, ?, ?)`,
			i, "hash-row-"+string(rune('0'+i)), ts, time.UnixMilli(ts).UTC().Format(time.RFC3339Nano),
			"gpt-5", `{"blob":"`+payload+`"}`, 10, ts,
		); err != nil {
			_ = db.Close()
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if _, err := db.Exec(`pragma wal_checkpoint(truncate)`); err != nil {
		_ = db.Close()
		t.Fatalf("checkpoint: %v", err)
	}
	_ = db.Close()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(sourcePath + suffix)
	}
	raw, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])

	t.Run("multi-row batch stops before exceeding soft byte budget", func(t *testing.T) {
		svc, err := New(Options{
			SourcePath:            sourcePath,
			SourceSHA256:          sha,
			ForbiddenTargetDir:    targetDir,
			MaxBatchResponseBytes: 4096,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		t.Cleanup(func() { _ = svc.Close() })

		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderOpenPath, strings.NewReader(`{"expectedSha256":"`+sha+`"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("open status = %d", rec.Code)
		}

		rec = httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderReadBatchPath,
			strings.NewReader(`{"afterId":0,"maxId":10,"beforeTimestampMs":9999999999999,"limit":100}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("read-batch status = %d, body=%s", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() > 4096 {
			t.Fatalf("response size = %d, exceeded budget 4096", rec.Body.Len())
		}
		var resp worker.BackfillReaderReadBatchResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(resp.Rows) < 1 || len(resp.Rows) >= 5 {
			t.Fatalf("expected partial prefix (1..4 rows), got %d", len(resp.Rows))
		}
	})

	t.Run("single over-limit row returns 413 row_too_large", func(t *testing.T) {
		svc, err := New(Options{
			SourcePath:            sourcePath,
			SourceSHA256:          sha,
			ForbiddenTargetDir:    targetDir,
			MaxBatchResponseBytes: 512,
			MaxRowResponseBytes:   1024,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		t.Cleanup(func() { _ = svc.Close() })

		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderOpenPath, strings.NewReader(`{"expectedSha256":"`+sha+`"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("open status = %d", rec.Code)
		}

		rec = httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, worker.BackfillReaderReadBatchPath,
			strings.NewReader(`{"afterId":0,"maxId":10,"beforeTimestampMs":9999999999999,"limit":10}`)))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized single row status = %d, want 413 (body=%s)", rec.Code, rec.Body.String())
		}
		var errBody worker.BackfillReaderErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
			t.Fatalf("decode error body: %v", err)
		}
		if errBody.Code != worker.BackfillReaderCodeRowTooLarge {
			t.Fatalf("oversized single row code = %q, want %q", errBody.Code, worker.BackfillReaderCodeRowTooLarge)
		}
	})
}

func TestServiceRejectsRelativeAllowedSourceRoot(t *testing.T) {
	sourceDir := t.TempDir()
	baseTS := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sourcePath, sha := createTestFrozenSourceDB(t, sourceDir, "usage.sqlite", 1, baseTS)
	if _, err := New(Options{
		SourcePath:        sourcePath,
		SourceSHA256:      sha,
		AllowedSourceRoot: "relative/root",
	}); err == nil {
		t.Fatal("expected New to reject relative AllowedSourceRoot")
	}
}
