package system

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	credentiallineagedomain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/requestbody"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
)

const maxCredentialHistoryRequestBytes = 4096

type credentialHistoryActionRequest struct {
	ID       string `json:"id"`
	Revision *int64 `json:"revision"`
}

// CredentialHistory returns the 1.x -> v2 credential history status.
// By default fields are masked; ?display=full adds unmasked display labels
// resolved from verified live bindings for authenticated Manager admins.
func (h *Handler) CredentialHistory(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeCredentialHistory(w, r, middleware.CredentialHistoryPath, http.MethodGet) {
		return
	}
	displayFull, err := parseCredentialHistoryDisplayFull(r)
	if err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	var status credentiallineagedomain.HistoryStatus
	if displayFull {
		status, err = h.App.CredentialLineageService.HistoryStatusFull(r.Context())
	} else {
		status, err = h.App.CredentialLineageService.HistoryStatus(r.Context())
	}
	if err != nil {
		log.Printf("credential history status failed: %v", err)
		response.Error(w, http.StatusServiceUnavailable, errors.New("credential history is unavailable"))
		return
	}
	if status.Items == nil {
		status.Items = []credentiallineagedomain.HistoryItem{}
	}
	response.JSON(w, http.StatusOK, status)
}

func parseCredentialHistoryDisplayFull(r *http.Request) (bool, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false, errors.New("invalid credential history query")
	}
	values := query["display"]
	if len(values) == 0 {
		return false, nil
	}
	if len(values) > 1 {
		return false, errors.New("duplicate display query parameter")
	}
	switch strings.TrimSpace(values[0]) {
	case "", "masked":
		return false, nil
	case "full":
		return true, nil
	default:
		return false, errors.New("display must be masked or full")
	}
}

// ConfirmCredentialHistory confirms one pending credential history link.
func (h *Handler) ConfirmCredentialHistory(w http.ResponseWriter, r *http.Request) {
	h.handleCredentialHistoryItemAction(w, r, middleware.CredentialHistoryConfirmPath, "confirm")
}

// RevokeCredentialHistory revokes one credential history link.
func (h *Handler) RevokeCredentialHistory(w http.ResponseWriter, r *http.Request) {
	h.handleCredentialHistoryItemAction(w, r, middleware.CredentialHistoryRevokePath, "revoke")
}

// RescanCredentialHistory requests a new credential history scan.
func (h *Handler) RescanCredentialHistory(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeCredentialHistory(w, r, middleware.CredentialHistoryRescanPath, http.MethodPost) {
		return
	}
	var input struct{}
	if err := decodeCredentialHistory(w, r, &input, true); err != nil {
		writeCredentialHistoryDecodeError(w, err)
		return
	}
	if err := h.App.CredentialLineageService.HistoryAction(r.Context(), "rescan", "", 0); err != nil {
		writeCredentialHistoryActionError(w, "rescan", err)
		return
	}
	if h.App.CredentialHistoryWake != nil {
		h.App.CredentialHistoryWake()
	}
	response.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) handleCredentialHistoryItemAction(w http.ResponseWriter, r *http.Request, path, action string) {
	if !h.authorizeCredentialHistory(w, r, path, http.MethodPost) {
		return
	}
	var input credentialHistoryActionRequest
	if err := decodeCredentialHistory(w, r, &input, false); err != nil {
		writeCredentialHistoryDecodeError(w, err)
		return
	}
	if input.ID == "" || strings.TrimSpace(input.ID) != input.ID {
		response.Error(w, http.StatusBadRequest, errors.New("id is required"))
		return
	}
	if input.Revision == nil || *input.Revision < 1 {
		response.Error(w, http.StatusBadRequest, errors.New("revision must be a positive integer"))
		return
	}
	if err := h.App.CredentialLineageService.HistoryAction(r.Context(), action, input.ID, *input.Revision); err != nil {
		writeCredentialHistoryActionError(w, action, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// The router rejects cross-site origins before this Manager Admin check.
func (h *Handler) authorizeCredentialHistory(w http.ResponseWriter, r *http.Request, path, method string) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path != path || r.URL.EscapedPath() != path {
		http.NotFound(w, r)
		return false
	}
	if r.Method != method {
		response.MethodNotAllowed(w)
		return false
	}
	if h.App == nil || h.App.AdminAuthService == nil {
		response.JSON(w, http.StatusInternalServerError, map[string]any{
			"error": "authorization failed",
			"code":  "request_failed",
		})
		return false
	}
	if !middleware.AuthorizeAdmin(w, r, h.App.AdminAuthService) {
		return false
	}
	if h.App.CredentialLineageService == nil {
		response.Error(w, http.StatusServiceUnavailable, errors.New("credential history is unavailable"))
		return false
	}
	return true
}

func decodeCredentialHistory[T any](w http.ResponseWriter, r *http.Request, out *T, optional bool) error {
	invalid := errors.New("invalid credential history request")
	if r.Body == nil || r.Body == http.NoBody {
		if optional {
			return nil
		}
		return invalid
	}
	defer func() { _ = r.Body.Close() }()
	decoder := json.NewDecoder(http.MaxBytesReader(requestbody.UnwrapRootResponseWriter(w), r.Body, maxCredentialHistoryRequestBytes))
	decoder.DisallowUnknownFields()
	var decoded *T
	if err := decoder.Decode(&decoded); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return err
		}
		if optional && errors.Is(err, io.EOF) {
			return nil
		}
		return invalid
	}
	if decoded == nil {
		return invalid
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return err
		}
		return invalid
	}
	*out = *decoded
	return nil
}

func writeCredentialHistoryDecodeError(w http.ResponseWriter, err error) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		response.Error(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
		return
	}
	response.Error(w, http.StatusBadRequest, err)
}

func writeCredentialHistoryActionError(w http.ResponseWriter, action string, err error) {
	if errors.Is(err, credentiallineagedomain.ErrHistoryStale) {
		response.JSON(w, http.StatusConflict, map[string]string{
			"code":  "history_stale",
			"error": "credential history state has changed; refresh and retry",
		})
		return
	}
	log.Printf("credential history %s failed: %v", action, err)
	response.Error(w, http.StatusServiceUnavailable, errors.New("credential history is unavailable"))
}
