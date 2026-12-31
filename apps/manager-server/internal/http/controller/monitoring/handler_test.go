package monitoring

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagecube"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	adminauthsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	monitoringsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestHandleAccountHistoryRejectsUnknownTargetFields(t *testing.T) {
	st := newHandlerTestStore(t)
	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st),
	}}
	req := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/account-history",
		bytes.NewBufferString(`{"accounts":[{"source_hash":"source-only"}]}`),
	)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	recorder := httptest.NewRecorder()

	handler.Handle(recorder, req)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "source_hash") {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}

func TestHandleAccountWindowUsageRejectsUnknownTargetFields(t *testing.T) {
	st := newHandlerTestStore(t)
	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st),
	}}
	req := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/account-window-usage",
		bytes.NewBufferString(`{"windows":[{"row_key":"row-1","window_key":"5h","from_ms":1,"to_ms":2,"source_hash":"source-only"}]}`),
	)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	recorder := httptest.NewRecorder()

	handler.Handle(recorder, req)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "source_hash") {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}

func TestValidateAccountWindowUsageRequiresCredentialIdentity(t *testing.T) {
	base := monitoringsvc.AccountWindowUsageTarget{
		RowKey:           "row-1",
		ProviderWindowID: "weekly",
		FromMS:           1,
		ToMS:             2,
	}
	weak := base
	weak.AccountSnapshot = "legacy@example.com"
	weak.AuthIndex = "auth-legacy"
	if err := validateAccountWindowUsageRequest(monitoringsvc.AccountWindowUsageRequest{Windows: []monitoringsvc.AccountWindowUsageTarget{weak}}); err == nil || !strings.Contains(err.Error(), "credential identity") {
		t.Fatalf("weak identity error = %v", err)
	}

	for name, mutate := range map[string]func(*monitoringsvc.AccountWindowUsageTarget){
		"auth file": func(target *monitoringsvc.AccountWindowUsageTarget) {
			target.AuthFileSnapshot = "credential.json"
			target.AuthProviderSnapshot = "codex"
		},
		"legacy file source": func(target *monitoringsvc.AccountWindowUsageTarget) {
			target.Source = "credential.json"
			target.AuthProviderSnapshot = "codex"
		},
		"provider auth index": func(target *monitoringsvc.AccountWindowUsageTarget) {
			target.AuthProviderSnapshot = "codex"
			target.AuthIndex = "auth-1"
		},
	} {
		t.Run(name, func(t *testing.T) {
			target := base
			mutate(&target)
			if err := validateAccountWindowUsageRequest(monitoringsvc.AccountWindowUsageRequest{Windows: []monitoringsvc.AccountWindowUsageTarget{target}}); err != nil {
				t.Fatalf("valid credential identity rejected: %v", err)
			}
		})
	}

	for name, mutate := range map[string]func(*monitoringsvc.AccountWindowUsageTarget){
		"auth file without provider": func(target *monitoringsvc.AccountWindowUsageTarget) {
			target.AuthFileSnapshot = "credential.json"
		},
		"legacy file source without provider": func(target *monitoringsvc.AccountWindowUsageTarget) {
			target.Source = "credential.json"
		},
	} {
		t.Run(name, func(t *testing.T) {
			target := base
			mutate(&target)
			if err := validateAccountWindowUsageRequest(monitoringsvc.AccountWindowUsageRequest{Windows: []monitoringsvc.AccountWindowUsageTarget{target}}); err == nil || !strings.Contains(err.Error(), "auth_provider_snapshot") {
				t.Fatalf("providerless file identity error = %v", err)
			}
		})
	}
}

func TestHandleAccountHistoryValidatesRowKeysAndTargets(t *testing.T) {
	testCases := []struct {
		name        string
		body        string
		wantMessage string
	}{
		{
			name:        "missing row key",
			body:        `{"accounts":[{"auth_file_snapshot":"credential.json","auth_index":"auth-1"}]}`,
			wantMessage: "row_key is required",
		},
		{
			name:        "duplicate row key",
			body:        `{"accounts":[{"row_key":"row-1","auth_index":"auth-1"},{"row_key":"row-1","auth_index":"auth-2"}]}`,
			wantMessage: "row_key must be unique",
		},
		{
			name:        "missing target",
			body:        `{"accounts":[{"row_key":"row-1"}]}`,
			wantMessage: "at least one account target field is required",
		},
		{
			name:        "file target missing provider",
			body:        `{"accounts":[{"row_key":"row-1","auth_file_snapshot":"credential.json","auth_index":"auth-1"}]}`,
			wantMessage: "auth_provider_snapshot is required for file account targets",
		},
		{
			name:        "legacy file source missing provider",
			body:        `{"accounts":[{"row_key":"row-1","source":"credential.json","auth_index":"auth-1"}]}`,
			wantMessage: "auth_provider_snapshot is required for file account targets",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := executeAuthorizedMonitoringRequest(
				t,
				"/v0/management/monitoring/account-history",
				testCase.body,
			)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), testCase.wantMessage) {
				t.Fatalf("body = %s, want %q", recorder.Body.String(), testCase.wantMessage)
			}
		})
	}
}

func TestValidateAccountHistoryRequestTreatsRowKeysAsOpaque(t *testing.T) {
	err := validateAccountHistoryRequest(monitoringsvc.AccountHistoryRequest{
		Accounts: []monitoringsvc.AccountHistoryTarget{
			{RowKey: " row", AuthIndex: "auth-1"},
			{RowKey: "row", AuthIndex: "auth-2"},
		},
	})
	if err != nil {
		t.Fatalf("validate opaque row keys: %v", err)
	}
}

func executeAuthorizedMonitoringRequest(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	st := newHandlerTestStore(t)
	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st),
	}}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	recorder := httptest.NewRecorder()
	handler.Handle(recorder, req)
	return recorder
}

func newHandlerTestStore(t testing.TB) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	return st
}

func TestHandleAnalyticsDegradesGracefullyOnModelIdentityMismatch(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	st := store.New(sqlDB)
	t.Cleanup(func() { _ = st.Close() })

	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(ctx, credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-5.6-sol": {Prompt: 2, Completion: 8},
	}); err != nil {
		t.Fatalf("save model prices: %v", err)
	}

	fromMS := time.Date(2026, time.July, 2, 1, 0, 0, 0, time.UTC).UnixMilli()
	hour := time.Hour.Milliseconds()
	sumHex := func(label string) string {
		sum := sha256.Sum256([]byte(label))
		return hex.EncodeToString(sum[:])
	}
	events := []usage.Event{
		{
			EventHash:    sumHex("evt-prev"),
			TimestampMS:  fromMS - hour + 1_000,
			Timestamp:    time.UnixMilli(fromMS - hour + 1_000).UTC().Format(time.RFC3339Nano),
			Model:        "gpt-5.6-sol",
			Endpoint:     "POST /v1/chat/completions",
			Method:       "POST",
			Path:         "/v1/chat/completions",
			InputTokens:  100_000,
			OutputTokens: 20,
			TotalTokens:  100_020,
		},
		{
			EventHash:    sumHex("evt-curr"),
			TimestampMS:  fromMS + 1_000,
			Timestamp:    time.UnixMilli(fromMS + 1_000).UTC().Format(time.RFC3339Nano),
			Model:        "gpt-5.6-sol",
			Endpoint:     "POST /v1/chat/completions",
			Method:       "POST",
			Path:         "/v1/chat/completions",
			InputTokens:  120_000,
			OutputTokens: 50,
			TotalTokens:  120_050,
		},
	}
	if _, err := st.InsertEvents(ctx, events); err != nil {
		t.Fatalf("insert events: %v", err)
	}
	catchUpHandlerRollups(t, ctx, st)

	// 1. Comparison-only mismatch -> HTTP 200 with full primary metrics + comparison unavailable.
	if _, err := sqlDB.ExecContext(
		ctx,
		`update usage_hourly_aggregate_v1 set model = 'gpt-5.6-sol-tw', billing_model = 'gpt-5.6-sol-tw' where bucket_ms = ?`,
		fromMS-hour,
	); err != nil {
		t.Fatal(err)
	}

	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st, true),
	}}
	body := fmt.Sprintf(
		`{"from_ms":%d,"to_ms":%d,"now_ms":%d,"time_zone":"UTC","include":{"summary":true,"summary_comparison":true,"timeline":true,"model_stats":true,"granularity":"hour"}}`,
		fromMS, fromMS+hour, fromMS+hour,
	)
	doAnalytics := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v0/management/monitoring/analytics", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		handler.Handle(rec, req)
		return rec
	}

	rec := doAnalytics()
	if rec.Code != http.StatusOK {
		t.Fatalf("comparison mismatch status = %d body = %s", rec.Code, rec.Body.String())
	}
	var resp monitoringsvc.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Summary == nil || resp.Summary.TotalCalls != 1 || resp.Summary.TotalCost <= 0 {
		t.Fatalf("unexpected summary on comparison mismatch: %#v", resp.Summary)
	}
	if resp.SummaryComparison != nil {
		t.Fatalf("expected omitted comparison: %#v", resp.SummaryComparison)
	}
	if resp.Coverage == nil || !resp.Coverage.ComparisonPricingUnavailable || resp.Coverage.PricingUnavailable {
		t.Fatalf("unexpected coverage on comparison mismatch: %#v", resp.Coverage)
	}

	// 2. Primary mismatch -> HTTP 200 with non-pricing metrics + pricing_unavailable=true.
	if _, err := sqlDB.ExecContext(
		ctx,
		`update usage_hourly_aggregate_v1 set model = 'gpt-5.6-sol-tw', billing_model = 'gpt-5.6-sol-tw' where bucket_ms = ?`,
		fromMS,
	); err != nil {
		t.Fatal(err)
	}
	rec = doAnalytics()
	if rec.Code != http.StatusOK {
		t.Fatalf("primary mismatch status = %d body = %s", rec.Code, rec.Body.String())
	}
	resp = monitoringsvc.Response{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal primary degraded response: %v", err)
	}
	if resp.Summary == nil || resp.Summary.TotalCalls != 1 || resp.Summary.TotalTokens != 120_050 || resp.Summary.TotalCost != 0 {
		t.Fatalf("unexpected primary degraded summary: %#v", resp.Summary)
	}
	if resp.Coverage == nil || !resp.Coverage.PricingUnavailable || resp.Coverage.PricingDegradedReason != "model_identity_mismatch" {
		t.Fatalf("unexpected primary degraded coverage: %#v", resp.Coverage)
	}

	// 3. Real recovery DB error -> MUST still return HTTP 500.
	if _, err := sqlDB.ExecContext(ctx, `alter table usage_monitoring_event_projection_v1 rename column normalized_total_input_tokens to unavailable_tokens`); err != nil {
		t.Fatal(err)
	}
	rec = doAnalytics()
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("real recovery DB error must return HTTP 500, got status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleAnalyticsPricingRollupQueryErrorReturns500(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	st := store.New(sqlDB)
	t.Cleanup(func() { _ = st.Close() })

	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(ctx, credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-5.6-sol": {Prompt: 2, Completion: 8},
	}); err != nil {
		t.Fatalf("save model prices: %v", err)
	}

	fromMS := time.Date(2026, time.July, 2, 1, 0, 0, 0, time.UTC).UnixMilli()
	hour := time.Hour.Milliseconds()
	sumHex := func(label string) string {
		sum := sha256.Sum256([]byte(label))
		return hex.EncodeToString(sum[:])
	}
	events := []usage.Event{
		{
			EventHash:    sumHex("evt-archived"),
			TimestampMS:  fromMS + 1_000,
			Timestamp:    time.UnixMilli(fromMS + 1_000).UTC().Format(time.RFC3339Nano),
			Model:        "gpt-5.6-sol",
			Endpoint:     "POST /v1/chat/completions",
			Method:       "POST",
			Path:         "/v1/chat/completions",
			InputTokens:  100_000,
			OutputTokens: 20,
			TotalTokens:  100_020,
		},
		{
			EventHash:    sumHex("evt-live"),
			TimestampMS:  fromMS + hour + 1_000,
			Timestamp:    time.UnixMilli(fromMS + hour + 1_000).UTC().Format(time.RFC3339Nano),
			Model:        "gpt-5.6-sol",
			Endpoint:     "POST /v1/chat/completions",
			Method:       "POST",
			Path:         "/v1/chat/completions",
			InputTokens:  120_000,
			OutputTokens: 50,
			TotalTokens:  120_050,
		},
	}
	if _, err := st.InsertEvents(ctx, events); err != nil {
		t.Fatalf("insert events: %v", err)
	}
	catchUpHandlerRollups(t, ctx, st)

	// Simulate archived deletion of hour 0 while projection_v1 is clearing,
	// then trigger a real scan error on usage_pricing_hourly_rollups_v1.
	if _, err := sqlDB.ExecContext(ctx, `
		delete from usage_events where timestamp_ms < ?;
		update usage_monitoring_rollup_state set status = 'clearing' where rollup_name = 'projection_v1';
		update usage_pricing_hourly_rollups_v1 set failed = 'corrupt'
	`, fromMS+hour); err != nil {
		t.Fatalf("corrupt pricing rollup state: %v", err)
	}

	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st, true),
	}}
	body := fmt.Sprintf(
		`{"from_ms":%d,"to_ms":%d,"now_ms":%d,"time_zone":"UTC","include":{"summary":true,"timeline":true,"model_stats":true,"granularity":"hour"}}`,
		fromMS, fromMS+2*hour, fromMS+2*hour,
	)
	req := httptest.NewRequest(http.MethodPost, "/v0/management/monitoring/analytics", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("pricing rollup query error must return HTTP 500, got status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func catchUpHandlerRollups(t *testing.T, ctx context.Context, st *store.Store) {
	t.Helper()
	now := time.Now().UnixMilli()
	for {
		res, err := st.CatchUpUsageHourlyAggregate(ctx, 100, now)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Pending {
			break
		}
	}
	for {
		res, err := st.CatchUpUsageMonitoringProjection(ctx, 100, now)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Pending {
			break
		}
	}
	for {
		res, err := st.CatchUpUsagePricing(ctx, 100, now)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Pending {
			break
		}
	}
	var _ = (*sql.DB)(nil)
}

func TestHandleAnalyticsCubeAndClientsContractAndValidation(t *testing.T) {
	ctx := context.Background()
	st := newHandlerTestStore(t)
	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(ctx, credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{
		"gpt-4o": {Prompt: 2, Completion: 8},
	}); err != nil {
		t.Fatalf("save model prices: %v", err)
	}

	hourStart := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	lat := int64(250)
	sum := sha256.Sum256([]byte("handler-cube-1"))
	if _, err := st.InsertEvents(ctx, []usage.Event{{
		EventHash:            hex.EncodeToString(sum[:]),
		TimestampMS:          hourStart + 1000,
		Timestamp:            time.UnixMilli(hourStart + 1000).UTC().Format(time.RFC3339Nano),
		Model:                "gpt-4o",
		Provider:             "openai",
		AuthProviderSnapshot: "openai",
		AuthFileSnapshot:     "openai.json",
		Endpoint:             "POST /v1/chat/completions",
		Method:               "POST",
		Path:                 "/v1/chat/completions",
		InputTokens:          100,
		OutputTokens:         25,
		TotalTokens:          125,
		LatencyMS:            &lat,
		ClientCategory:       "codex-cli",
		UserAgent:            "codex-cli/1.0 Bearer sk-secret-1234567890abcdef",
	}}); err != nil {
		t.Fatalf("insert event: %v", err)
	}

	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st),
	}}

	for _, path := range []string{
		"/v0/management/monitoring/analytics/cube",
		"/v0/management/monitoring/analytics/clients",
	} {
		// 401 without auth.
		unauthReq := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`))
		unauthRec := httptest.NewRecorder()
		handler.Handle(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("POST %s without auth status = %d, want 401", path, unauthRec.Code)
		}

		// 405 on GET.
		getReq := httptest.NewRequest(http.MethodGet, path, nil)
		getReq.Header.Set("Authorization", "Bearer "+adminKey)
		getRec := httptest.NewRecorder()
		handler.Handle(getRec, getReq)
		if getRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s status = %d, want 405", path, getRec.Code)
		}

		// 400 on invalid window (from_ms >= to_ms).
		badReq := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, hourStart, hourStart)))
		badReq.Header.Set("Authorization", "Bearer "+adminKey)
		badRec := httptest.NewRecorder()
		handler.Handle(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("POST %s invalid window status = %d, want 400", path, badRec.Code)
		}
	}

	// 200 on cube endpoint matching frozen contract fields.
	cubeReq := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/analytics/cube",
		bytes.NewBufferString(fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"timezone":"UTC","granularity":"hour"}`, hourStart, hourStart+time.Hour.Milliseconds())),
	)
	cubeReq.Header.Set("Authorization", "Bearer "+adminKey)
	cubeRec := httptest.NewRecorder()
	handler.Handle(cubeRec, cubeReq)
	if cubeRec.Code != http.StatusOK {
		t.Fatalf("POST cube status = %d body = %s", cubeRec.Code, cubeRec.Body.String())
	}
	var cubePayload map[string]any
	if err := json.Unmarshal(cubeRec.Body.Bytes(), &cubePayload); err != nil {
		t.Fatalf("unmarshal cube payload: %v", err)
	}
	cols, ok := cubePayload["columns"].([]any)
	if !ok || len(cols) != 24 {
		t.Fatalf("cube columns = %#v, want 24 columns", cubePayload["columns"])
	}
	rows, ok := cubePayload["rows"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("cube rows = %#v, want 1 row", cubePayload["rows"])
	}
	if _, ok := cubePayload["comparison"].(map[string]any); !ok {
		t.Fatalf("cube comparison missing: %#v", cubePayload["comparison"])
	}

	// 200 on clients endpoint matching frozen contract fields.
	clientsReq := httptest.NewRequest(
		http.MethodPost,
		"/v0/management/monitoring/analytics/clients",
		bytes.NewBufferString(fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, hourStart, hourStart+time.Hour.Milliseconds())),
	)
	clientsReq.Header.Set("Authorization", "Bearer "+adminKey)
	clientsRec := httptest.NewRecorder()
	handler.Handle(clientsRec, clientsReq)
	if clientsRec.Code != http.StatusOK {
		t.Fatalf("POST clients status = %d body = %s", clientsRec.Code, clientsRec.Body.String())
	}
	if strings.Contains(clientsRec.Body.String(), "sk-secret") {
		t.Fatalf("clients payload leaked raw secret: %s", clientsRec.Body.String())
	}
	var clientsPayload monitoringsvc.AnalyticsClientsResponse
	if err := json.Unmarshal(clientsRec.Body.Bytes(), &clientsPayload); err != nil {
		t.Fatalf("unmarshal clients payload: %v", err)
	}
	if len(clientsPayload.Categories) != 1 || clientsPayload.Categories[0].Category != "codex-cli" {
		t.Fatalf("clients categories = %+v", clientsPayload.Categories)
	}
}

func TestHandleAnalyticsCubeAndClientsHardeningLimits(t *testing.T) {
	hourStart := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	tooLongSpanEnd := hourStart + int64(367*24*time.Hour/time.Millisecond)
	oversizedBody := fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"search_query":"%s"}`, hourStart, hourStart+time.Hour.Milliseconds(), strings.Repeat("a", maxAnalyticsRequestBytes))

	tooManyModels := make([]string, maxAnalyticsFilterSliceLen+1)
	for i := range tooManyModels {
		tooManyModels[i] = fmt.Sprintf("m-%d", i)
	}
	tooManyModelsJSON, err := json.Marshal(tooManyModels)
	if err != nil {
		t.Fatalf("marshal models: %v", err)
	}

	for _, path := range []string{
		"/v0/management/monitoring/analytics/cube",
		"/v0/management/monitoring/analytics/clients",
	} {
		// Body > 1 MiB -> 413 Request Entity Too Large.
		rec413 := executeAuthorizedMonitoringRequest(t, path, oversizedBody)
		if rec413.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("POST %s oversized body status = %d, want 413 (body=%s)", path, rec413.Code, rec413.Body.String())
		}

		// Unknown field -> 400 Bad Request.
		recUnknown := executeAuthorizedMonitoringRequest(
			t,
			path,
			fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"unexpected_field":true}`, hourStart, hourStart+time.Hour.Milliseconds()),
		)
		if recUnknown.Code != http.StatusBadRequest {
			t.Fatalf("POST %s unknown field status = %d, want 400 (body=%s)", path, recUnknown.Code, recUnknown.Body.String())
		}

		// Window span > 366 days -> 400 Bad Request.
		recSpan := executeAuthorizedMonitoringRequest(
			t,
			path,
			fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, hourStart, tooLongSpanEnd),
		)
		if recSpan.Code != http.StatusBadRequest {
			t.Fatalf("POST %s >366d span status = %d, want 400 (body=%s)", path, recSpan.Code, recSpan.Body.String())
		}

		// Filter slice > 256 -> 400 Bad Request.
		recFilter := executeAuthorizedMonitoringRequest(
			t,
			path,
			fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"filters":{"models":%s}}`, hourStart, hourStart+time.Hour.Milliseconds(), string(tooManyModelsJSON)),
		)
		if recFilter.Code != http.StatusBadRequest {
			t.Fatalf("POST %s >256 filter slice status = %d, want 400 (body=%s)", path, recFilter.Code, recFilter.Body.String())
		}
	}

	// Cube granularity & timezone validation.
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "invalid granularity",
			body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"granularity":"minute"}`, hourStart, hourStart+time.Hour.Milliseconds()),
		},
		{
			name: "Local timezone rejected",
			body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"timezone":"Local"}`, hourStart, hourStart+time.Hour.Milliseconds()),
		},
		{
			name: "invalid timezone rejected",
			body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"timezone":"Not/A_Zone"}`, hourStart, hourStart+time.Hour.Milliseconds()),
		},
		{
			name: "invalid compare_mode rejected",
			body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"compare_mode":"last_month"}`, hourStart, hourStart+time.Hour.Milliseconds()),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := executeAuthorizedMonitoringRequest(t, "/v0/management/monitoring/analytics/cube", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHandleAnalyticsCubeCompareModes(t *testing.T) {
	hourStart := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC).UnixMilli()
	hourEnd := hourStart + 2*time.Hour.Milliseconds()

	for _, tc := range []struct {
		name     string
		body     string
		wantMode string
	}{
		{
			name:     "default omitted",
			body:     fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"include_comparison":true}`, hourStart, hourEnd),
			wantMode: monitoringsvc.CubeCompareModePreviousSpan,
		},
		{
			name:     "same_time_previous_day",
			body:     fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"include_comparison":true,"compare_mode":"same_time_previous_day"}`, hourStart, hourEnd),
			wantMode: monitoringsvc.CubeCompareModeSameTimePreviousDay,
		},
		{
			name:     "same_time_previous_week",
			body:     fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"include_comparison":true,"compare_mode":"same_time_previous_week"}`, hourStart, hourEnd),
			wantMode: monitoringsvc.CubeCompareModeSameTimePreviousWeek,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := executeAuthorizedMonitoringRequest(t, "/v0/management/monitoring/analytics/cube", tc.body)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
			}
			var payload struct {
				Comparison *struct {
					CompareMode string `json:"compare_mode"`
				} `json:"comparison"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if payload.Comparison == nil || payload.Comparison.CompareMode != tc.wantMode {
				t.Fatalf("comparison.compare_mode = %+v, want %q", payload.Comparison, tc.wantMode)
			}
		})
	}
}

func TestHandleAnalyticsTelemetryContractAndHardening(t *testing.T) {
	ctx := context.Background()
	st := newHandlerTestStore(t)
	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(ctx, credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}

	hourStart := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	lat, ttft := int64(350), int64(100)
	status := 500
	streamTrue := true
	sum := sha256.Sum256([]byte("handler-telemetry-1"))
	if _, err := st.InsertEvents(ctx, []usage.Event{{
		EventHash:            hex.EncodeToString(sum[:]),
		TimestampMS:          hourStart + 1000,
		Timestamp:            time.UnixMilli(hourStart + 1000).UTC().Format(time.RFC3339Nano),
		Model:                "gpt-4o",
		RequestedModel:       "gpt-4o",
		ResolvedModel:        "gpt-4o-2026",
		ResponseModel:        "gpt-4o-2026",
		Provider:             "openai",
		AuthProviderSnapshot: "openai",
		AuthFileSnapshot:     "openai.json",
		Endpoint:             "POST /v1/chat/completions",
		Method:               "POST",
		Path:                 "/v1/chat/completions",
		InputTokens:          100,
		OutputTokens:         50,
		TotalTokens:          150,
		LatencyMS:            &lat,
		TTFTMS:               &ttft,
		Stream:               &streamTrue,
		Failed:               true,
		FailStatusCode:       status,
		FailCode:             "stream_truncated",
		FailSummary:          "stream interrupted",
		FailBody:             "SECRET_HANDLER_FAIL_BODY",
	}}); err != nil {
		t.Fatalf("insert event: %v", err)
	}

	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st),
	}}
	const path = "/v0/management/monitoring/analytics/telemetry"

	// 401 without auth.
	unauthReq := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`))
	unauthRec := httptest.NewRecorder()
	handler.Handle(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("POST %s without auth status = %d, want 401", path, unauthRec.Code)
	}

	// 405 on GET.
	getReq := httptest.NewRequest(http.MethodGet, path, nil)
	getReq.Header.Set("Authorization", "Bearer "+adminKey)
	getRec := httptest.NewRecorder()
	handler.Handle(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET %s status = %d, want 405", path, getRec.Code)
	}

	// 200 with strict contract fields and zero fail_body leak.
	okBody := fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"timezone":"UTC","granularity":"hour","tps_mode":"exclude_ttft","dimension":"model"}`, hourStart, hourStart+time.Hour.Milliseconds())
	okReq := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(okBody))
	okReq.Header.Set("Authorization", "Bearer "+adminKey)
	okRec := httptest.NewRecorder()
	handler.Handle(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("POST %s status = %d body = %s", path, okRec.Code, okRec.Body.String())
	}
	if strings.Contains(okRec.Body.String(), "SECRET_HANDLER_FAIL_BODY") {
		t.Fatalf("telemetry response leaked fail_body: %s", okRec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(okRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal telemetry payload: %v", err)
	}
	for _, field := range []string{"buckets", "by_dimension", "model_provider_matrix", "scatter", "failure_groups", "substitution_pairs"} {
		arr, ok := payload[field].([]any)
		if !ok || arr == nil {
			t.Fatalf("telemetry field %q = %#v, want non-null array", field, payload[field])
		}
	}

	// 413 oversized body.
	oversizedBody := fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"search_query":"%s"}`, hourStart, hourStart+time.Hour.Milliseconds(), strings.Repeat("a", maxAnalyticsRequestBytes))
	rec413 := executeAuthorizedMonitoringRequest(t, path, oversizedBody)
	if rec413.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", rec413.Code)
	}

	// 400 validation matrix.
	tooLongSpanEnd := hourStart + int64(367*24*time.Hour/time.Millisecond)
	tooManyModels := make([]string, maxAnalyticsFilterSliceLen+1)
	for i := range tooManyModels {
		tooManyModels[i] = fmt.Sprintf("m-%d", i)
	}
	tooManyModelsJSON, err := json.Marshal(tooManyModels)
	if err != nil {
		t.Fatalf("marshal models: %v", err)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "unknown field", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"extra":1}`, hourStart, hourStart+time.Hour.Milliseconds())},
		{name: "invalid window", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, hourStart, hourStart)},
		{name: "span > 366d", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, hourStart, tooLongSpanEnd)},
		{name: "filter > 256", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"filters":{"models":%s}}`, hourStart, hourStart+time.Hour.Milliseconds(), string(tooManyModelsJSON))},
		{name: "week granularity rejected", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"granularity":"week"}`, hourStart, hourStart+time.Hour.Milliseconds())},
		{name: "invalid tps_mode", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"tps_mode":"raw"}`, hourStart, hourStart+time.Hour.Milliseconds())},
		{name: "invalid dimension", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"dimension":"api_key"}`, hourStart, hourStart+time.Hour.Milliseconds())},
		{name: "Local timezone rejected", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"timezone":"Local"}`, hourStart, hourStart+time.Hour.Milliseconds())},
		{name: "invalid timezone rejected", body: fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"timezone":"Invalid/Zone"}`, hourStart, hourStart+time.Hour.Milliseconds())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := executeAuthorizedMonitoringRequest(t, path, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHandleAnalyticsCubeReturns422WhenRowLimitExceeded(t *testing.T) {
	ctx := context.Background()
	st := newHandlerTestStore(t)
	const adminKey = "cpamp_test_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(ctx, credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}

	hourStart := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).UnixMilli()
	sqlDB := st.SQLDB()
	// Seed the ready cube so this exercises the HTTP row limit without also
	// benchmarking the raw SQLite GROUP BY under the request deadline.
	revision, err := usagecube.StructureRevision(ctx, sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		with recursive seq(i) as (select 1 union all select i+1 from seq where i < 40001)
		insert into usage_analytics_hourly_cube_v1 (
			structure_revision, bucket_ms, analytics_model, billing_model, pricing_model,
			context_threshold_tokens, service_tier, provider, api_key_hash, auth_file_snapshot,
			failed, calls, updated_at_ms
		)
		select ?, ?, 'm-' || i, '', '', 0, '', '', '', '', 0, 1, ? from seq
	`, revision, hourStart, hourStart); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `update usage_analytics_cube_state
		set status = 'ready', structure_revision = ?, schema_version = ? where rollup_name = ?`,
		revision, usagecube.SchemaVersion, usagecube.RollupName); err != nil {
		t.Fatal(err)
	}

	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st),
	}}
	body := fmt.Sprintf(`{"from_ms":%d,"to_ms":%d,"timezone":"UTC","granularity":"week","include_comparison":false}`, hourStart, hourStart+time.Hour.Milliseconds())
	req := httptest.NewRequest(http.MethodPost, "/v0/management/monitoring/analytics/cube", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "analytics cube row limit exceeded") {
		t.Fatalf("cube overflow status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleAnalyticsEndpointsRejectTrailingJSONTokens(t *testing.T) {
	hourStart := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	validJSON := fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, hourStart, hourStart+time.Hour.Milliseconds())

	for _, path := range []string{
		"/v0/management/monitoring/analytics/cube",
		"/v0/management/monitoring/analytics/clients",
		"/v0/management/monitoring/analytics/telemetry",
	} {
		t.Run(path, func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				body       string
				wantStatus int
			}{
				{name: "trailing object", body: validJSON + `{}`, wantStatus: http.StatusBadRequest},
				{name: "trailing garbage", body: validJSON + ` trailing`, wantStatus: http.StatusBadRequest},
				{name: "trailing whitespace allowed", body: validJSON + " \n\t ", wantStatus: http.StatusOK},
			} {
				t.Run(tc.name, func(t *testing.T) {
					rec := executeAuthorizedMonitoringRequest(t, path, tc.body)
					if rec.Code != tc.wantStatus {
						t.Fatalf("POST %s (%s) status = %d, want %d (body=%s)", path, tc.name, rec.Code, tc.wantStatus, rec.Body.String())
					}
				})
			}
		})
	}
}

func TestWriteAnalyticsQueryLimitError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeAnalyticsQueryError(rec, fmt.Errorf("internal detail: %w", monitoringsvc.ErrAnalyticsQueryLimitExceeded))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "narrow the time range or filters") || strings.Contains(rec.Body.String(), "internal detail") {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestHandleMonitoringAnalyticsAndClientsSanitizeUserAgentOutputs(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage-ua.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	st := store.New(sqlDB)
	t.Cleanup(func() { _ = st.Close() })

	const adminKey = "cpamp_test_ua_key"
	credential, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(ctx, credential); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}

	hourStart := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixMilli()
	samples := []struct {
		key string
		ua  string
	}{
		{"ua-basic-comment", "Basic (comment) dXNlcjpwYXNz"},
		{"ua-basic-codex", "Basic (comment) codex"},
		{"ua-comment-nested-basic", "(Basic (comment) codex)"},
		{"ua-bearer-colon", "Bearer: ci-staging-token"},
		{"ua-compact-auth-token", "Authorization:Bearer (comment) ci-staging-token"},
		{"ua-compact-auth-codex", "Authorization:Bearer (comment) codex"},
		{"ua-token-label", "Token ci-staging-val"},
		{"ua-token-paren-secret", "token=(ci-staging-token)"},
		{"ua-token-quoted-paren", `token="(note) SecretClient/1.0"`},
		{"ua-token-open-paren", "token=(note HiddenClient/1.0)"},
		{"ua-token-unclosed-paren", "token=(note UnclosedClient/1.0"},
		{"ua-escaped-comment", `(foo \) hidden-comment/1.0) RealClient/2.0`},
		{"ua-random-b64", "aP7mQ8vZ2_kX6cJ9rT4nFw"},
		{"ua-hostname", "gateway.internal/tenant/1.2"},
		{"ua-codex-desktop", "Codex Desktop/26.803.41515 (Mac OS 26.5.2; arm64)"},
	}
	hashes := make(map[string]string, len(samples))
	events := make([]usage.Event, 0, len(samples))
	for i, s := range samples {
		sum := sha256.Sum256([]byte(s.key))
		hash := hex.EncodeToString(sum[:])
		hashes[s.key] = hash
		ts := hourStart + int64(i+1)*1000
		events = append(events, usage.Event{
			EventHash:            hash,
			TimestampMS:          ts,
			Timestamp:            time.UnixMilli(ts).UTC().Format(time.RFC3339Nano),
			Model:                "gpt-5",
			Provider:             "openai",
			AuthProviderSnapshot: "openai",
			AuthFileSnapshot:     "openai.json",
			Endpoint:             "POST /v1/responses",
			Method:               "POST",
			Path:                 "/v1/responses",
			InputTokens:          10,
			OutputTokens:         5,
			TotalTokens:          15,
			UserAgent:            s.ua,
		})
	}
	if _, err := st.InsertEvents(ctx, events); err != nil {
		t.Fatalf("insert events: %v", err)
	}

	// Verify actual persisted SQLite user_agent values preserve full baseline
	// credential scrubbing (line-wide Authorization headers, parenthesized values,
	// and quoted assignments spanning parentheses).
	wantPersisted := map[string]string{
		"ua-compact-auth-token": "Authorization:[redacted]",
		"ua-compact-auth-codex": "Authorization:[redacted]",
		"ua-token-paren-secret": "token=[redacted]",
		"ua-token-quoted-paren": `token="[redacted]"`,
	}
	for key, wantUA := range wantPersisted {
		var storedUA string
		if err := sqlDB.QueryRowContext(ctx, `select user_agent from usage_events where event_hash = ?`, hashes[key]).Scan(&storedUA); err != nil {
			t.Fatalf("query persisted user_agent for %s: %v", key, err)
		}
		if storedUA != wantUA {
			t.Fatalf("persisted user_agent[%s] = %q, want %q", key, storedUA, wantUA)
		}
	}

	// Seed a legacy broken-boundary row directly via raw SQL (bypassing current write
	// sanitization) to verify the read boundary independently.
	legacySum := sha256.Sum256([]byte("ua-legacy-broken-paren"))
	legacyHash := hex.EncodeToString(legacySum[:])
	legacyTS := hourStart + int64(len(samples)+1)*1000
	if _, err := sqlDB.ExecContext(ctx, `insert into usage_events (
		event_hash, timestamp_ms, timestamp, model, provider,
		auth_provider_snapshot, auth_file_snapshot, endpoint, method, path,
		input_tokens, output_tokens, total_tokens, failed,
		user_agent, client_category, created_at_ms
	) values (?, ?, ?, 'gpt-5', 'openai', 'openai', 'openai.json', 'POST /v1/responses', 'POST', '/v1/responses', 10, 5, 15, 0, ?, 'other', ?)`,
		legacyHash, legacyTS, time.UnixMilli(legacyTS).UTC().Format(time.RFC3339Nano),
		"token=[redacted] LegacyHidden/1.0)", legacyTS,
	); err != nil {
		t.Fatalf("raw-sql seed legacy event: %v", err)
	}
	catchUpHandlerRollups(t, ctx, st)

	handler := &Handler{App: &app.Context{
		AdminAuthService:  adminauthsvc.New(config.Config{}, st),
		MonitoringService: monitoringsvc.New(st, true),
	}}

	forbiddenFragments := []string{
		"dXNlcjpwYXNz",
		"ci-staging-token",
		"ci-staging-val",
		"SecretClient",
		"HiddenClient",
		"UnclosedClient",
		"LegacyHidden",
		"hidden-comment",
		"aP7mQ8vZ2_kX6cJ9rT4nFw",
		"gateway.internal",
	}

	analyticsBody := fmt.Sprintf(
		`{"from_ms":%d,"to_ms":%d,"now_ms":%d,"time_zone":"UTC","include":{"events_page":{"page":1,"page_size":50}}}`,
		hourStart, hourStart+time.Hour.Milliseconds(), hourStart+time.Hour.Milliseconds(),
	)
	analyticsReq := httptest.NewRequest(http.MethodPost, "/v0/management/monitoring/analytics", bytes.NewBufferString(analyticsBody))
	analyticsReq.Header.Set("Authorization", "Bearer "+adminKey)
	analyticsRec := httptest.NewRecorder()
	handler.Handle(analyticsRec, analyticsReq)
	if analyticsRec.Code != http.StatusOK {
		t.Fatalf("POST analytics status = %d body = %s", analyticsRec.Code, analyticsRec.Body.String())
	}
	for _, forbidden := range forbiddenFragments {
		if strings.Contains(analyticsRec.Body.String(), forbidden) {
			t.Fatalf("analytics payload leaked %q: %s", forbidden, analyticsRec.Body.String())
		}
	}
	if !strings.Contains(analyticsRec.Body.String(), `"Codex Desktop/26.803.41515"`) ||
		!strings.Contains(analyticsRec.Body.String(), `"RealClient/2.0"`) {
		t.Fatalf("analytics payload missing expected sanitized prefixes: %s", analyticsRec.Body.String())
	}

	clientsBody := fmt.Sprintf(`{"from_ms":%d,"to_ms":%d}`, hourStart, hourStart+time.Hour.Milliseconds())
	clientsReq := httptest.NewRequest(http.MethodPost, "/v0/management/monitoring/analytics/clients", bytes.NewBufferString(clientsBody))
	clientsReq.Header.Set("Authorization", "Bearer "+adminKey)
	clientsRec := httptest.NewRecorder()
	handler.Handle(clientsRec, clientsReq)
	if clientsRec.Code != http.StatusOK {
		t.Fatalf("POST clients status = %d body = %s", clientsRec.Code, clientsRec.Body.String())
	}
	for _, forbidden := range forbiddenFragments {
		if strings.Contains(clientsRec.Body.String(), forbidden) {
			t.Fatalf("clients payload leaked %q: %s", forbidden, clientsRec.Body.String())
		}
	}
	var clientsPayload monitoringsvc.AnalyticsClientsResponse
	if err := json.Unmarshal(clientsRec.Body.Bytes(), &clientsPayload); err != nil {
		t.Fatalf("unmarshal clients payload: %v", err)
	}
	byCat := make(map[string]monitoringsvc.AnalyticsClientCategoryRow, len(clientsPayload.Categories))
	for _, row := range clientsPayload.Categories {
		byCat[row.Category] = row
	}
	if codex := byCat["codex-cli"]; codex.Calls != 1 || len(codex.RawPrefixes) != 1 || codex.RawPrefixes[0] != "Codex Desktop/26.803.41515" {
		t.Fatalf("codex-cli row = %+v, want 1 call and [Codex Desktop/26.803.41515]", codex)
	}
	if other := byCat["other"]; other.Calls != 15 || len(other.RawPrefixes) != 1 || other.RawPrefixes[0] != "RealClient/2.0" {
		t.Fatalf("other row = %+v, want 15 calls and [RealClient/2.0]", other)
	}
}
