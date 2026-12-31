package setup

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/requestbody"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	setupsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/setup"
)

// MaxSetupBodyBytes bounds the setup request body the same way managerconfig
// bounds a whole-config write; setup is a closed-shape write and has no reason
// to accept an unbounded body.
const MaxSetupBodyBytes int64 = 64 << 10

type Handler struct {
	App *app.Context
}

func (h *Handler) Setup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.MethodNotAllowed(w)
		return
	}
	if !middleware.AuthorizeAdmin(w, r, h.App.AdminAuthService) {
		return
	}
	if r.Body != nil && r.Body != http.NoBody {
		defer r.Body.Close()
	}
	decoder := json.NewDecoder(http.MaxBytesReader(requestbody.UnwrapRootResponseWriter(w), r.Body, MaxSetupBodyBytes))
	var req setupsvc.Request
	if err := decoder.Decode(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			response.Error(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
			return
		}
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	// A second JSON value or non-whitespace tail is not a valid setup request.
	// An oversized tail still answers 413 so the body bound is enforced while
	// scanning trailing data, not only while decoding the first value.
	if _, err := decoder.Token(); err != io.EOF {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			response.Error(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
			return
		}
		response.Error(w, http.StatusBadRequest, errors.New("unexpected trailing request data"))
		return
	}
	result, err := h.App.SetupService.Setup(r.Context(), req, r.Header.Get("Authorization"))
	if err != nil {
		response.Error(w, response.SetupErrorStatus(err), err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}
