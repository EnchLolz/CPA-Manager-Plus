package monitoring

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateWrappedRequestAndNoStoreHeaders(t *testing.T) {
	h := &Handler{}

	// 1. GET must return 405 with Cache-Control: no-store.
	for _, path := range []string{
		"/v0/management/monitoring/analytics/wrapped/summary",
		"/v0/management/monitoring/analytics/wrapped/highlights",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		if strings.HasSuffix(path, "summary") {
			h.handleAnalyticsWrappedSummary(rec, req)
		} else {
			h.handleAnalyticsWrappedHighlights(rec, req)
		}
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s status = %d, want 405", path, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want no-store", path, cc)
		}
	}

	// 2. Unknown JSON field rejected strictly (400) with Cache-Control: no-store.
	badReq := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/analytics/wrapped/summary",
		bytes.NewBufferString(`{"mode":"calendar_year","year":2026,"unexpected_field":true}`),
	)
	badRec := httptest.NewRecorder()
	h.handleAnalyticsWrappedSummary(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", badRec.Code)
	}
	if cc := badRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("unknown field Cache-Control = %q, want no-store", cc)
	}

	// 3. Invalid timezone ("Local") rejected.
	tzReq := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/analytics/wrapped/summary",
		bytes.NewBufferString(`{"mode":"calendar_year","year":2026,"timezone":"Local"}`),
	)
	tzRec := httptest.NewRecorder()
	h.handleAnalyticsWrappedSummary(tzRec, tzReq)
	if tzRec.Code != http.StatusBadRequest {
		t.Fatalf("Local timezone status = %d, want 400", tzRec.Code)
	}

	// 4. api_key scope without api_key_hash rejected.
	scopeReq := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/analytics/wrapped/highlights",
		bytes.NewBufferString(`{"mode":"trailing_365d","scope":{"kind":"api_key"}}`),
	)
	scopeRec := httptest.NewRecorder()
	h.handleAnalyticsWrappedHighlights(scopeRec, scopeReq)
	if scopeRec.Code != http.StatusBadRequest {
		t.Fatalf("missing api_key_hash status = %d, want 400", scopeRec.Code)
	}

	// 5. Custom window > 366 days rejected.
	spanReq := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/analytics/wrapped/summary",
		bytes.NewBufferString(`{"mode":"custom","from_ms":1700000000000,"to_ms":1750000000000}`),
	)
	spanRec := httptest.NewRecorder()
	h.handleAnalyticsWrappedSummary(spanRec, spanReq)
	if spanRec.Code != http.StatusBadRequest {
		t.Fatalf("excessive window status = %d, want 400", spanRec.Code)
	}
}
