package managerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const maxManagerConfigPutBodyBytes int64 = 64 << 10

type Handler struct {
	App *app.Context
}

func (h *Handler) Handle(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !h.authorizeRead(w, r) {
			return
		}
		closeUnreadManagerConfigBody(w, r)
		result, err := h.App.ManagerConfigService.Get(r.Context())
		if err != nil {
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		response.JSON(w, http.StatusOK, result)
	case http.MethodPut:
		ok, err := h.App.AdminAuthService.VerifySubmittedExternalConfigHeader(
			r.Context(),
			r.Header.Get("Authorization"),
			store.ManagerConfig{},
		)
		if err != nil {
			closeUnreadManagerConfigBody(w, r)
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			closeUnreadManagerConfigBody(w, r)
			response.Error(w, http.StatusUnauthorized, errors.New("invalid admin key"))
			return
		}
		if hasUnsupportedManagerConfigContentEncoding(r.Header) {
			closeUnreadManagerConfigBody(w, r)
			response.Error(w, http.StatusUnsupportedMediaType, errors.New("unsupported content encoding"))
			return
		}
		if r.ContentLength > maxManagerConfigPutBodyBytes {
			closeUnreadManagerConfigBody(w, r)
			response.Error(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
			return
		}
		var req struct {
			Config store.ManagerConfig `json:"config"`
		}
		bodyReader := r.Body
		if bodyReader == nil {
			bodyReader = http.NoBody
		}
		body, readErr := io.ReadAll(http.MaxBytesReader(unwrapRootResponseWriter(w), bodyReader, maxManagerConfigPutBodyBytes))
		if readErr != nil || !utf8.Valid(body) {
			status := http.StatusBadRequest
			if readErr != nil {
				closeUnreadManagerConfigBody(w, r)
				var maxBytesErr *http.MaxBytesError
				if errors.As(readErr, &maxBytesErr) {
					status = http.StatusRequestEntityTooLarge
				}
			} else {
				readErr = errors.New("invalid request body")
			}
			response.Error(w, status, readErr)
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		if err := decoder.Decode(&req); err != nil {
			response.Error(w, http.StatusBadRequest, err)
			return
		}
		if _, err := decoder.Token(); err != io.EOF {
			response.Error(w, http.StatusBadRequest, errors.New("unexpected trailing request data"))
			return
		}
		result, err := h.App.ManagerConfigService.Update(r.Context(), req.Config)
		if err != nil {
			response.Error(w, response.ManagerConfigErrorStatus(err), err)
			return
		}
		response.JSON(w, http.StatusOK, result)
	default:
		closeUnreadManagerConfigBody(w, r)
		response.MethodNotAllowed(w)
	}
}

func closeUnreadManagerConfigBody(w http.ResponseWriter, r *http.Request) {
	if r == nil || r.Body == nil || r.Body == http.NoBody || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		return
	}
	if !r.ProtoAtLeast(2, 0) {
		w.Header().Set("Connection", "close")
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Unix(1, 0))
}

func hasUnsupportedManagerConfigContentEncoding(header http.Header) bool {
	if len(header) == 0 {
		return false
	}
	for key, values := range header {
		if !strings.EqualFold(key, "Connection") {
			continue
		}
		for _, raw := range values {
			for _, part := range strings.Split(raw, ",") {
				if strings.EqualFold(strings.TrimSpace(part), "Content-Encoding") {
					return true
				}
			}
		}
	}
	for key, values := range header {
		if !strings.EqualFold(key, "Content-Encoding") {
			continue
		}
		if len(values) == 0 {
			return true
		}
		for _, raw := range values {
			if strings.TrimSpace(raw) == "" {
				return true
			}
			for _, part := range strings.Split(raw, ",") {
				token := strings.TrimSpace(part)
				if token == "" || !strings.EqualFold(token, "identity") {
					return true
				}
			}
		}
	}
	return false
}

func unwrapRootResponseWriter(w http.ResponseWriter) http.ResponseWriter {
	type unwrapper interface {
		Unwrap() http.ResponseWriter
	}
	for w != nil {
		u, ok := w.(unwrapper)
		if !ok {
			return w
		}
		next := u.Unwrap()
		if next == nil || next == w {
			return w
		}
		w = next
	}
	return nil
}

func (h *Handler) authorizeRead(w http.ResponseWriter, r *http.Request) bool {
	ok, err := h.App.AdminAuthService.VerifyPanelHeader(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		closeUnreadManagerConfigBody(w, r)
		response.Error(w, http.StatusInternalServerError, err)
		return false
	}
	if ok {
		return true
	}
	setup, setupOK, err := h.App.ManagerConfigService.ResolveSetup(r.Context())
	if err != nil {
		closeUnreadManagerConfigBody(w, r)
		response.Error(w, http.StatusInternalServerError, err)
		return false
	}
	if !setupOK || setup.ManagementKey == "" {
		return true
	}
	closeUnreadManagerConfigBody(w, r)
	response.Error(w, http.StatusUnauthorized, errors.New("invalid admin key"))
	return false
}

// ValidateCPAConnection is the strict server-side CPA connection validation
// endpoint used by the installer after a connection import. It requires CPAMP
// admin auth, ignores any client-supplied CPA Management Key, resolves the
// connection Manager Server actually uses, and propagates every CPA upstream
// failure (auth, network, 5xx) as a non-2xx response so the installer fails
// closed instead of committing a migration on a false positive.
func (h *Handler) ValidateCPAConnection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		closeUnreadManagerConfigBody(w, r)
		response.MethodNotAllowed(w)
		return
	}
	ok, err := h.App.AdminAuthService.VerifyHeader(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		closeUnreadManagerConfigBody(w, r)
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		closeUnreadManagerConfigBody(w, r)
		response.Error(w, http.StatusUnauthorized, errors.New("invalid admin key"))
		return
	}
	closeUnreadManagerConfigBody(w, r)
	result, err := h.App.ManagerConfigService.ValidateCPAConnection(r.Context())
	if err != nil {
		response.Error(w, http.StatusBadGateway, err)
		return
	}
	if !result.Configured {
		response.Error(w, http.StatusConflict, errors.New("CPA connection is not configured"))
		return
	}
	response.JSON(w, http.StatusOK, result)
}
