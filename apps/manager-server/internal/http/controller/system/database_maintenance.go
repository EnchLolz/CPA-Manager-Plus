package system

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/derivedmaintenance"
)

func (h *Handler) RunDatabaseMaintenance(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeDatabaseMaintenance(w, r, middleware.DatabaseMaintenanceRunPath) {
		return
	}
	var input struct {
		AcknowledgeSubscribeGap json.RawMessage `json:"acknowledgeSubscribeGap"`
	}
	if err := decodeDatabaseMaintenance(w, r, &input, true); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	var acknowledge bool
	switch string(input.AcknowledgeSubscribeGap) {
	case "true":
		acknowledge = true
	case "", "false":
	default:
		response.Error(w, http.StatusBadRequest, errors.New("acknowledgeSubscribeGap must be a boolean"))
		return
	}
	status, httpStatus, code, err := h.App.DerivedMaintenance.Run(r.Context(), acknowledge)
	writeDatabaseMaintenanceResult(w, status, httpStatus, code, err)
}

func (h *Handler) CancelDatabaseMaintenance(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeDatabaseMaintenance(w, r, middleware.DatabaseMaintenanceCancelPath) {
		return
	}
	var input struct {
		OperationID string `json:"operationId"`
	}
	if err := decodeDatabaseMaintenance(w, r, &input, false); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(input.OperationID) == "" {
		response.Error(w, http.StatusBadRequest, errors.New("operationId is required"))
		return
	}
	status, httpStatus, code, err := h.App.DerivedMaintenance.Cancel(r.Context(), input.OperationID)
	writeDatabaseMaintenanceResult(w, status, httpStatus, code, err)
}

// The router checks requests from other origins before this Admin check.
func (h *Handler) authorizeDatabaseMaintenance(w http.ResponseWriter, r *http.Request, path string) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path != path || r.URL.EscapedPath() != path {
		http.NotFound(w, r)
		return false
	}
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return false
	}
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return false
	}
	if h.App.DerivedMaintenance == nil {
		response.Error(w, http.StatusServiceUnavailable, errors.New("database maintenance is unavailable"))
		return false
	}
	return true
}

func decodeDatabaseMaintenance[T any](w http.ResponseWriter, r *http.Request, out *T, optional bool) error {
	invalid := errors.New("invalid database maintenance request")
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var decoded *T
	if err := decoder.Decode(&decoded); err != nil {
		if optional && errors.Is(err, io.EOF) {
			return nil
		}
		return invalid
	}
	if decoded == nil {
		return invalid
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return invalid
	}
	*out = *decoded
	return nil
}

func writeDatabaseMaintenanceResult(w http.ResponseWriter, status derivedmaintenance.Status, httpStatus int, code string, err error) {
	if err != nil {
		response.Error(w, http.StatusServiceUnavailable, errors.New("database maintenance is unavailable"))
		return
	}
	payload := map[string]any{"databaseMaintenance": status}
	if code != "" {
		payload["code"] = code
		payload["error"] = databaseMaintenanceMessage(code)
	}
	response.JSON(w, httpStatus, payload)
}

func databaseMaintenanceMessage(code string) string {
	switch code {
	case "self_update_active":
		return "A Manager update is in progress"
	case "archive_active":
		return "Usage archive work is active or queued"
	case "historical_backfill_active":
		return "Historical usage backfill is not finished"
	case "subscribe_gap_ack_required":
		return "Acknowledge the possible collection gap before starting"
	case "offline_maintenance_required":
		return "The remaining work requires offline maintenance"
	case "insufficient_disk_space":
		return "Not enough disk space for database maintenance"
	case "startup_write_freeze":
		return "Startup reconciliation has not finished"
	case "operation_mismatch":
		return "The selected database maintenance operation is no longer active"
	default:
		return "Database maintenance cannot start"
	}
}
