package monitoring

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/requestbody"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	monitoringsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
)

const (
	maxAnalyticsRequestBytes   = 1 << 20
	maxAnalyticsWindowSpanMS   = int64(366 * 24 * time.Hour / time.Millisecond)
	maxAnalyticsFilterSliceLen = 256
)

type Handler struct {
	App *app.Context
}

func (h *Handler) Handle(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}

	path := strings.TrimRight(r.URL.Path, "/")
	if path == "/v0/management/monitoring/header-snapshots" {
		h.handleHeaderSnapshots(w, r)
		return
	}
	if path == "/v0/management/monitoring/account-history" {
		h.handleAccountHistory(w, r)
		return
	}
	if path == "/v0/management/monitoring/account-window-usage" {
		h.handleAccountWindowUsage(w, r)
		return
	}
	if path == "/v0/management/monitoring/analytics/cube" {
		h.handleAnalyticsCube(w, r)
		return
	}
	if path == "/v0/management/monitoring/analytics/clients" {
		h.handleAnalyticsClients(w, r)
		return
	}
	if path == "/v0/management/monitoring/analytics/telemetry" {
		h.handleAnalyticsTelemetry(w, r)
		return
	}
	if path == "/v0/management/monitoring/analytics/wrapped/summary" {
		h.handleAnalyticsWrappedSummary(w, r)
		return
	}
	if path == "/v0/management/monitoring/analytics/wrapped/highlights" {
		h.handleAnalyticsWrappedHighlights(w, r)
		return
	}
	if path == "/v0/management/monitoring/analytics/wrapped/story" {
		h.handleAnalyticsWrappedStory(w, r)
		return
	}
	if path != "/v0/management/monitoring/analytics" {
		response.MethodNotAllowed(w)
		return
	}
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}

	var req monitoringsvc.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateRequest(req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}

	result, err := h.App.MonitoringService.Analytics(r.Context(), req)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) HandleAnalyticsCube(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}
	h.handleAnalyticsCube(w, r)
}

func (h *Handler) HandleAnalyticsClients(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}
	h.handleAnalyticsClients(w, r)
}

func (h *Handler) HandleAnalyticsTelemetry(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}
	h.handleAnalyticsTelemetry(w, r)
}

func (h *Handler) HandleAnalyticsWrappedSummary(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}
	h.handleAnalyticsWrappedSummary(w, r)
}

func (h *Handler) HandleAnalyticsWrappedHighlights(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}
	h.handleAnalyticsWrappedHighlights(w, r)
}

func (h *Handler) HandleAnalyticsWrappedStory(w http.ResponseWriter, r *http.Request) {
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}
	h.handleAnalyticsWrappedStory(w, r)
}

func (h *Handler) handleAnalyticsCube(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.AnalyticsCubeRequest
	if !decodeStrictAnalyticsJSON(w, r, &req) {
		return
	}
	if err := validateAnalyticsWindow(req.FromMS, req.ToMS); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAnalyticsFilters(req.Filters); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAnalyticsGranularity(req.Granularity); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAnalyticsTimezone(req.Timezone); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAnalyticsCompareMode(req.CompareMode); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AnalyticsCube(r.Context(), req)
	if err != nil {
		writeAnalyticsQueryError(w, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) handleAnalyticsClients(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.AnalyticsClientsRequest
	if !decodeStrictAnalyticsJSON(w, r, &req) {
		return
	}
	if err := validateAnalyticsWindow(req.FromMS, req.ToMS); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAnalyticsFilters(req.Filters); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AnalyticsClients(r.Context(), req)
	if err != nil {
		writeAnalyticsQueryError(w, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) handleAnalyticsTelemetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.AnalyticsTelemetryRequest
	if !decodeStrictAnalyticsJSON(w, r, &req) {
		return
	}
	if err := validateAnalyticsWindow(req.FromMS, req.ToMS); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAnalyticsFilters(req.Filters); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAnalyticsTimezone(req.Timezone); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateTelemetryGranularity(req.Granularity); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateTelemetryTPSMode(req.TPSMode); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateTelemetryDimension(req.Dimension); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AnalyticsTelemetry(r.Context(), req)
	if err != nil {
		writeAnalyticsQueryError(w, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) handleAnalyticsWrappedSummary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.WrappedRequest
	if !decodeStrictAnalyticsJSON(w, r, &req) {
		return
	}
	if err := validateWrappedRequest(req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AnalyticsWrappedSummary(r.Context(), req)
	if err != nil {
		writeAnalyticsQueryError(w, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) handleAnalyticsWrappedHighlights(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.WrappedRequest
	if !decodeStrictAnalyticsJSON(w, r, &req) {
		return
	}
	if err := validateWrappedRequest(req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AnalyticsWrappedHighlights(r.Context(), req)
	if err != nil {
		writeAnalyticsQueryError(w, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) handleAnalyticsWrappedStory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.WrappedRequest
	if !decodeStrictAnalyticsJSON(w, r, &req) {
		return
	}
	if err := validateWrappedRequest(req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AnalyticsWrappedStory(r.Context(), req)
	if err != nil {
		writeAnalyticsQueryError(w, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func validateWrappedRequest(req monitoringsvc.WrappedRequest) error {
	if err := validateAnalyticsTimezone(req.Timezone); err != nil {
		return err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" && (req.FromMS != 0 || req.ToMS != 0) {
		mode = monitoringsvc.WrappedModeCustom
	}
	switch mode {
	case "", monitoringsvc.WrappedModeCalendarYear:
		if req.Year != 0 && (req.Year < 2000 || req.Year > 2100) {
			return errors.New("year must be between 2000 and 2100")
		}
	case monitoringsvc.WrappedModeTrailing365D:
	case monitoringsvc.WrappedModeCustom:
		if err := validateAnalyticsWindow(req.FromMS, req.ToMS); err != nil {
			return err
		}
	default:
		return errors.New("mode must be calendar_year, trailing_365d, or custom")
	}
	scopeKind := strings.ToLower(strings.TrimSpace(req.Scope.Kind))
	if len(req.Scope.APIKeyHash) > 256 {
		return errors.New("scope.api_key_hash exceeds maximum length")
	}
	switch scopeKind {
	case "", monitoringsvc.WrappedScopeInstance:
	case monitoringsvc.WrappedScopeAPIKey:
		if strings.TrimSpace(req.Scope.APIKeyHash) == "" {
			return errors.New("scope.api_key_hash is required when scope.kind is api_key")
		}
	default:
		return errors.New("scope.kind must be instance or api_key")
	}
	return nil
}

func writeAnalyticsQueryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, monitoringsvc.ErrAnalyticsQueryLimitExceeded):
		response.Error(w, http.StatusUnprocessableEntity, monitoringsvc.ErrAnalyticsQueryLimitExceeded)
	case errors.Is(err, monitoringsvc.ErrCubeRowLimitExceeded):
		response.Error(w, http.StatusUnprocessableEntity, err)
	case errors.Is(err, context.DeadlineExceeded):
		response.Error(w, http.StatusGatewayTimeout, errors.New("analytics query timed out"))
	default:
		response.Error(w, http.StatusInternalServerError, err)
	}
}

func decodeStrictAnalyticsJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(requestbody.UnwrapRootResponseWriter(w), r.Body, maxAnalyticsRequestBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			response.Error(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
			return false
		}
		response.Error(w, http.StatusBadRequest, err)
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			response.Error(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
			return false
		}
		response.Error(w, http.StatusBadRequest, errors.New("request body must contain a single JSON object"))
		return false
	}
	return true
}

func (h *Handler) handleAccountHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.AccountHistoryRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAccountHistoryRequest(req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AccountHistory(r.Context(), req)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) handleAccountWindowUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	var req monitoringsvc.AccountWindowUsageRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAccountWindowUsageRequest(req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.AccountWindowUsage(r.Context(), req)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func (h *Handler) handleHeaderSnapshots(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		response.MethodNotAllowed(w)
		return
	}
	query := r.URL.Query()
	days, err := parseOptionalInt(query.Get("days"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	limit, err := parseOptionalInt(query.Get("limit"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := h.App.MonitoringService.HeaderSnapshots(r.Context(), monitoringsvc.HeaderSnapshotsRequest{
		Days:  days,
		Limit: limit,
	})
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func validateRequest(req monitoringsvc.Request) error {
	if err := validateAnalyticsWindow(req.FromMS, req.ToMS); err != nil {
		return err
	}
	if req.Include.EventsPage != nil && req.Include.EventsPage.Limit > 50000 {
		return errors.New("events_page.limit must be less than or equal to 50000")
	}
	return nil
}

func validateAnalyticsWindow(fromMS, toMS int64) error {
	if fromMS <= 0 || toMS <= 0 || fromMS >= toMS {
		return errors.New("from_ms and to_ms are required and from_ms must be less than to_ms")
	}
	if toMS-fromMS > maxAnalyticsWindowSpanMS {
		return errors.New("time range must not exceed 366 days")
	}
	return nil
}

func validateAnalyticsFilters(filters monitoringsvc.Filters) error {
	checks := []struct {
		name   string
		values []string
	}{
		{name: "models", values: filters.Models},
		{name: "providers", values: filters.Providers},
		{name: "accounts", values: filters.Accounts},
		{name: "credential_ids", values: filters.CredentialIDs},
		{name: "auth_files", values: filters.AuthFiles},
		{name: "auth_indices", values: filters.AuthIndices},
		{name: "api_key_hashes", values: filters.APIKeyHashes},
		{name: "source_hashes", values: filters.SourceHashes},
		{name: "project_ids", values: filters.ProjectIDs},
		{name: "request_types", values: filters.RequestTypes},
		{name: "header_error_kinds", values: filters.HeaderErrorKinds},
		{name: "header_error_codes", values: filters.HeaderErrorCodes},
		{name: "header_quota_plans", values: filters.HeaderQuotaPlans},
		{name: "header_trace_ids", values: filters.HeaderTraceIDs},
		{name: "client_categories", values: filters.ClientCategories},
		{name: "fail_codes", values: filters.FailCodes},
	}
	for _, check := range checks {
		if len(check.values) > maxAnalyticsFilterSliceLen {
			return errors.New("filters." + check.name + " exceeds maximum length of 256")
		}
	}
	return nil
}

func validateAnalyticsGranularity(granularity string) error {
	switch strings.ToLower(strings.TrimSpace(granularity)) {
	case "", "auto", "hour", "day", "week":
		return nil
	default:
		return errors.New("granularity must be one of auto, hour, day, or week")
	}
}

func validateAnalyticsCompareMode(compareMode string) error {
	switch strings.ToLower(strings.TrimSpace(compareMode)) {
	case "",
		monitoringsvc.CubeCompareModePreviousSpan,
		monitoringsvc.CubeCompareModeSameTimePreviousDay,
		monitoringsvc.CubeCompareModeSameTimePreviousWeek:
		return nil
	default:
		return errors.New("compare_mode must be one of previous_span, same_time_previous_day, or same_time_previous_week")
	}
}

func validateTelemetryGranularity(granularity string) error {
	switch strings.ToLower(strings.TrimSpace(granularity)) {
	case "", "auto", "hour", "day":
		return nil
	default:
		return errors.New("granularity must be one of auto, hour, or day")
	}
}

func validateTelemetryTPSMode(tpsMode string) error {
	switch strings.ToLower(strings.TrimSpace(tpsMode)) {
	case "", monitoringsvc.TelemetryTPSModeExcludeTTFT, monitoringsvc.TelemetryTPSModeIncludeTTFT:
		return nil
	default:
		return errors.New("tps_mode must be exclude_ttft or include_ttft")
	}
}

func validateTelemetryDimension(dimension string) error {
	switch strings.ToLower(strings.TrimSpace(dimension)) {
	case "", monitoringsvc.TelemetryDimensionModel, monitoringsvc.TelemetryDimensionProvider, monitoringsvc.TelemetryDimensionCredential:
		return nil
	default:
		return errors.New("dimension must be model, provider, or credential")
	}
}

func validateAnalyticsTimezone(tz string) error {
	trimmed := strings.TrimSpace(tz)
	if trimmed == "" {
		return nil
	}
	if strings.EqualFold(trimmed, "Local") {
		return errors.New("timezone must be UTC or a valid IANA timezone name")
	}
	if _, err := time.LoadLocation(trimmed); err != nil {
		return errors.New("timezone must be UTC or a valid IANA timezone name")
	}
	return nil
}

func validateAccountHistoryRequest(req monitoringsvc.AccountHistoryRequest) error {
	if len(req.Accounts) == 0 {
		return errors.New("accounts are required")
	}
	if len(req.Accounts) > 200 {
		return errors.New("accounts must be less than or equal to 200")
	}
	rowKeys := make(map[string]struct{}, len(req.Accounts))
	for _, account := range req.Accounts {
		if strings.TrimSpace(account.RowKey) == "" {
			return errors.New("row_key is required")
		}
		if _, exists := rowKeys[account.RowKey]; exists {
			return errors.New("row_key must be unique")
		}
		rowKeys[account.RowKey] = struct{}{}
		if strings.TrimSpace(account.AccountKey) == "" &&
			strings.TrimSpace(account.AccountSnapshot) == "" &&
			strings.TrimSpace(account.AuthLabelSnapshot) == "" &&
			strings.TrimSpace(account.AuthFileSnapshot) == "" &&
			strings.TrimSpace(account.AuthProjectIDSnapshot) == "" &&
			strings.TrimSpace(account.AuthIndex) == "" &&
			strings.TrimSpace(account.Source) == "" {
			return errors.New("at least one account target field is required")
		}
		if !monitoringsvc.AccountHistoryTargetHasRequiredProvider(account) {
			return errors.New("auth_provider_snapshot is required for file account targets")
		}
	}
	return nil
}

func validateAccountWindowUsageRequest(req monitoringsvc.AccountWindowUsageRequest) error {
	if len(req.Windows) == 0 {
		return errors.New("windows are required")
	}
	if len(req.Windows) > 400 {
		return errors.New("windows must be less than or equal to 400")
	}
	for _, window := range req.Windows {
		if strings.TrimSpace(window.RowKey) == "" {
			return errors.New("row_key is required")
		}
		if strings.TrimSpace(window.ProviderWindowID) == "" && strings.TrimSpace(window.WindowKey) == "" {
			return errors.New("provider_window_id is required")
		}
		if window.FromMS <= 0 || window.ToMS <= 0 || window.FromMS >= window.ToMS {
			return errors.New("from_ms and to_ms are required and from_ms must be less than to_ms")
		}
		if !monitoringsvc.AccountWindowUsageTargetHasRequiredProvider(window) {
			return errors.New("auth_provider_snapshot is required for file account targets")
		}
		if !monitoringsvc.AccountWindowUsageTargetHasCredentialIdentity(window) {
			return errors.New("account target credential identity is required")
		}
	}
	return nil
}

func parseOptionalInt(value string) (int, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, nil
	}
	parsed, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, err
	}
	if parsed < 0 {
		return 0, errors.New("query value must be greater than or equal to 0")
	}
	return parsed, nil
}
