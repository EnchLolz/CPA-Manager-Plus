package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	credentiallineagedomain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	credentiallineagesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
)

func credentialHistoryHandlerForTest(t *testing.T) (*Handler, string, *atomic.Int32) {
	t.Helper()
	h, st, adminKey := systemHandlerForTest(t)
	h.App.CredentialLineageService = credentiallineagesvc.New(st.CredentialLineage, time.Now)
	var wakes atomic.Int32
	h.App.CredentialHistoryWake = func() { wakes.Add(1) }
	return h, adminKey, &wakes
}

func TestCredentialHistoryGetStatusBoundaries(t *testing.T) {
	h, adminKey, _ := credentialHistoryHandlerForTest(t)

	// Missing auth -> 401 with no-store.
	unauthReq := httptest.NewRequest(http.MethodGet, middleware.CredentialHistoryPath, nil)
	unauthRec := httptest.NewRecorder()
	h.CredentialHistory(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized || unauthRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unauth GET = %d cc=%q body=%s", unauthRec.Code, unauthRec.Header().Get("Cache-Control"), unauthRec.Body.String())
	}
	if !strings.Contains(unauthRec.Body.String(), "invalid admin key") {
		t.Fatalf("expected Manager admin key error, got %s", unauthRec.Body.String())
	}

	// Wrong method -> 405.
	postReq := httptest.NewRequest(http.MethodPost, middleware.CredentialHistoryPath, strings.NewReader(`{}`))
	postReq.Header.Set("Authorization", "Bearer "+adminKey)
	postRec := httptest.NewRecorder()
	h.CredentialHistory(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST GET-only route = %d, want 405", postRec.Code)
	}

	// Non-canonical paths -> 404.
	for _, target := range []string{
		middleware.CredentialHistoryPath + "/",
		"/usage-service/credential%2dhistory",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		h.CredentialHistory(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", target, rec.Code)
		}
	}

	// Nil service -> 503.
	nilSvcHandler := *h
	nilApp := *h.App
	nilApp.CredentialLineageService = nil
	nilSvcHandler.App = &nilApp
	nilReq := httptest.NewRequest(http.MethodGet, middleware.CredentialHistoryPath, nil)
	nilReq.Header.Set("Authorization", "Bearer "+adminKey)
	nilRec := httptest.NewRecorder()
	nilSvcHandler.CredentialHistory(nilRec, nilReq)
	if nilRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil service GET = %d, want 503", nilRec.Code)
	}

	// Authorized GET -> 200 with non-null items array and no-store.
	okReq := httptest.NewRequest(http.MethodGet, middleware.CredentialHistoryPath, nil)
	okReq.Header.Set("Authorization", "Bearer "+adminKey)
	okRec := httptest.NewRecorder()
	h.CredentialHistory(okRec, okReq)
	if okRec.Code != http.StatusOK || okRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("authorized GET = %d cc=%q body=%s", okRec.Code, okRec.Header().Get("Cache-Control"), okRec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(okRec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	itemsRaw, ok := raw["items"]
	if !ok || strings.TrimSpace(string(itemsRaw)) == "null" {
		t.Fatalf("items must be a JSON array, got %s", okRec.Body.String())
	}
	var parsed credentiallineagedomain.HistoryStatus
	if err := json.Unmarshal(okRec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal HistoryStatus: %v", err)
	}
	if parsed.Items == nil {
		t.Fatalf("decoded items slice is nil: %s", okRec.Body.String())
	}

	// Explicit display query parameter validation.
	for _, target := range []string{
		middleware.CredentialHistoryPath + "?display=masked",
		middleware.CredentialHistoryPath + "?display=full",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		h.CredentialHistory(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s = %d cc=%q body=%s", target, rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
		}
	}
	for _, target := range []string{
		middleware.CredentialHistoryPath + "?display=invalid",
		middleware.CredentialHistoryPath + "?display=masked&display=full",
		middleware.CredentialHistoryPath + "?display=%ZZ",
		middleware.CredentialHistoryPath + "?display=full&display=%ZZ",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		h.CredentialHistory(rec, req)
		if rec.Code != http.StatusBadRequest || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s = %d cc=%q body=%s, want 400", target, rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
		}
	}
}

func TestCredentialHistoryActionRequestValidationAndErrorMapping(t *testing.T) {
	h, adminKey, wakes := credentialHistoryHandlerForTest(t)

	for _, tc := range []struct {
		name    string
		path    string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{name: "confirm", path: middleware.CredentialHistoryConfirmPath, handler: h.ConfirmCredentialHistory},
		{name: "revoke", path: middleware.CredentialHistoryRevokePath, handler: h.RevokeCredentialHistory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GET on POST endpoint -> 405.
			getReq := httptest.NewRequest(http.MethodGet, tc.path, nil)
			getReq.Header.Set("Authorization", "Bearer "+adminKey)
			getRec := httptest.NewRecorder()
			tc.handler(getRec, getReq)
			if getRec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("GET %s = %d, want 405", tc.path, getRec.Code)
			}

			// Invalid bodies -> 400.
			for _, body := range []string{
				``,
				`null`,
				`{`,
				`{}`,
				`{"id":"abc"}`,
				`{"id":"   ","revision":1}`,
				`{"id":" abc ","revision":1}`,
				`{"id":"abc","revision":-1}`,
				`{"id":"abc","revision":"1"}`,
				`{"id":"abc","revision":1.5}`,
				`{"id":"abc","revision":1,"extra":true}`,
				`{"id":"abc","revision":1} {}`,
			} {
				req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+adminKey)
				rec := httptest.NewRecorder()
				tc.handler(rec, req)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("POST %s body=%q = %d %s, want 400", tc.path, body, rec.Code, rec.Body.String())
				}
			}

			// Oversized body -> 413.
			big := `{"id":"` + strings.Repeat("a", maxCredentialHistoryRequestBytes) + `","revision":1}`
			bigReq := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(big))
			bigReq.Header.Set("Authorization", "Bearer "+adminKey)
			bigRec := httptest.NewRecorder()
			tc.handler(bigRec, bigReq)
			if bigRec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("POST %s oversized = %d %s, want 413", tc.path, bigRec.Code, bigRec.Body.String())
			}
		})
	}

	// Rescan rejects unknown fields, null, trailing tokens, and oversized bodies.
	for _, body := range []string{`null`, `{"id":"x"}`, `{} {}`} {
		req := httptest.NewRequest(http.MethodPost, middleware.CredentialHistoryRescanPath, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		h.RescanCredentialHistory(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST rescan body=%q = %d %s, want 400", body, rec.Code, rec.Body.String())
		}
	}
	if wakes.Load() != 0 {
		t.Fatalf("invalid rescan requests woke worker %d times", wakes.Load())
	}

	// Valid empty JSON body on rescan wakes worker iff service accepts (200).
	rescanReq := httptest.NewRequest(http.MethodPost, middleware.CredentialHistoryRescanPath, strings.NewReader(`{}`))
	rescanReq.Header.Set("Authorization", "Bearer "+adminKey)
	rescanRec := httptest.NewRecorder()
	h.RescanCredentialHistory(rescanRec, rescanReq)
	switch rescanRec.Code {
	case http.StatusOK:
		if wakes.Load() != 1 || !strings.Contains(rescanRec.Body.String(), `"ok":true`) {
			t.Fatalf("rescan 200 contract mismatch: wakes=%d body=%s", wakes.Load(), rescanRec.Body.String())
		}
	case http.StatusConflict:
		if wakes.Load() != 0 || !strings.Contains(rescanRec.Body.String(), `"history_stale"`) {
			t.Fatalf("rescan 409 contract mismatch: wakes=%d body=%s", wakes.Load(), rescanRec.Body.String())
		}
	default:
		t.Fatalf("rescan {} = %d %s, want 200 or 409", rescanRec.Code, rescanRec.Body.String())
	}

	// Nil App/AdminAuthService fails closed with 500 rather than panicking.
	nilHandler := &Handler{}
	panicCheckRec := httptest.NewRecorder()
	nilHandler.CredentialHistory(panicCheckRec, httptest.NewRequest(http.MethodGet, middleware.CredentialHistoryPath, nil).WithContext(context.Background()))
	if panicCheckRec.Code != http.StatusInternalServerError {
		t.Fatalf("nil handler GET = %d, want 500", panicCheckRec.Code)
	}

	// Wrapped ErrHistoryStale maps to 409 history_stale.
	staleRec := httptest.NewRecorder()
	writeCredentialHistoryActionError(staleRec, "confirm", fmt.Errorf("stale link: %w", credentiallineagedomain.ErrHistoryStale))
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Body.String(), `"history_stale"`) {
		t.Fatalf("stale error = %d %s, want 409 history_stale", staleRec.Code, staleRec.Body.String())
	}

	// Arbitrary internal errors map to 503 without leaking details.
	errRec := httptest.NewRecorder()
	writeCredentialHistoryActionError(errRec, "confirm", errors.New("sqlite internal secret detail"))
	if errRec.Code != http.StatusServiceUnavailable || strings.Contains(errRec.Body.String(), "secret detail") {
		t.Fatalf("internal error = %d %s, want sanitized 503", errRec.Code, errRec.Body.String())
	}
}

func TestCredentialHistoryGetDisplayProjectionAndSummary(t *testing.T) {
	h, st, adminKey := systemHandlerForTest(t)
	h.App.CredentialLineageService = credentiallineagesvc.New(st.CredentialLineage, time.Now)
	db := st.SQLDB()
	ctx := context.Background()

	const email = "alice.verified@example.test"
	const file = "antigravity-alice.json"
	for _, stmt := range []string{
		`insert into upgrade_operations(id,source_kind,source_version,stage,source_fingerprint_before,source_fingerprint_after,
			backup_manifest_sha256,domains_done,reconciliation,verification,revision,created_at_ms,updated_at_ms)
			values(1,'upgraded-legacy','1.16.0','complete','before','after','manifest',
			'["source_copy","cpa_config"]','{"historyMode":"full"}',
			'{"targetMode":"managed","domains":["source_copy","cpa_config"],"sourceFingerprint":"after","observedAtMs":150}',1,100,150)`,
		`insert into gateway_credential_identities(id,revision,lifecycle,created_at_ms,updated_at_ms)
			values('cred-1',1,'active',110,110)`,
		`insert into gateway_credential_source_bindings(credential_id,runtime_identity,source_auth_id,auth_index,
			provider,physical_name,account_snapshot,first_seen_at_ms,last_seen_at_ms)
			values('cred-1','runtime','` + file + `','new-idx-9999','antigravity','` + file + `','` + email + `',110,110)`,
		`insert into usage_events(event_hash,timestamp_ms,timestamp,model,provider,auth_index,auth_file_snapshot,
			account_snapshot,total_tokens,created_at_ms)
			values('legacy-1',90,'t','m','antigravity','old-idx-1111','` + file + `','` + email + `',120,90)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}

	for range 8 {
		more, err := h.App.CredentialLineageService.HistoryStep(ctx)
		if err != nil {
			t.Fatalf("HistoryStep: %v", err)
		}
		if !more {
			break
		}
	}

	// Unauthorized ?display=full must still fail closed with 401.
	unauthFullRec := httptest.NewRecorder()
	h.CredentialHistory(unauthFullRec, httptest.NewRequest(http.MethodGet, middleware.CredentialHistoryPath+"?display=full", nil))
	if unauthFullRec.Code != http.StatusUnauthorized || strings.Contains(unauthFullRec.Body.String(), email) {
		t.Fatalf("unauthorized ?display=full = %d body=%s", unauthFullRec.Code, unauthFullRec.Body.String())
	}

	// Default and explicit masked omit fullAccount while emitting waitingReason + summary.
	for _, target := range []string{middleware.CredentialHistoryPath, middleware.CredentialHistoryPath + "?display=masked"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		h.CredentialHistory(rec, req)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), email) {
			t.Fatalf("GET %s leaked email or failed: %d body=%s", target, rec.Code, rec.Body.String())
		}
		var status credentiallineagedomain.HistoryStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatalf("decode %s: %v", target, err)
		}
		if status.State != "waiting" || status.WaitingReason != credentiallineagedomain.HistoryWaitingNewUsage ||
			status.Summary == nil || status.Summary.TotalFiles != 1 || status.Summary.WaitingUsageFiles != 1 ||
			len(status.Items) != 1 || status.Items[0].FullAccount != "" {
			t.Fatalf("masked status mismatch for %s: %+v", target, status)
		}
	}

	// Explicit ?display=full emits verified fullAccount while keeping indexes masked.
	fullReq := httptest.NewRequest(http.MethodGet, middleware.CredentialHistoryPath+"?display=full", nil)
	fullReq.Header.Set("Authorization", "Bearer "+adminKey)
	fullRec := httptest.NewRecorder()
	h.CredentialHistory(fullRec, fullReq)
	if fullRec.Code != http.StatusOK {
		t.Fatalf("GET ?display=full = %d body=%s", fullRec.Code, fullRec.Body.String())
	}
	var fullStatus credentiallineagedomain.HistoryStatus
	if err := json.Unmarshal(fullRec.Body.Bytes(), &fullStatus); err != nil {
		t.Fatalf("decode full status: %v", err)
	}
	if len(fullStatus.Items) != 1 || fullStatus.Items[0].FullAccount != email ||
		strings.Contains(fullRec.Body.String(), "old-idx-1111") || strings.Contains(fullRec.Body.String(), "new-idx-9999") {
		t.Fatalf("full status projection mismatch: %+v body=%s", fullStatus, fullRec.Body.String())
	}
}
