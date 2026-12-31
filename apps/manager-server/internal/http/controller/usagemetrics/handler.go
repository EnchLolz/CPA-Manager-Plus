// Package usagemetrics serves the Usage page and the live account markers.
// Personal fork addition.
package usagemetrics

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	usagemetricssvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/usagemetrics"
)

const (
	Path         = "/v0/management/usage-metrics"
	LivePath     = Path + "/live"
	ActivityPath = Path + "/activity"
	FailuresPath = Path + "/failures"
)

type Handler struct {
	app     *app.Context
	service *usagemetricssvc.Service
}

func New(appCtx *app.Context) *Handler {
	return &Handler{
		app:     appCtx,
		service: usagemetricssvc.New(appCtx.Store, appCtx.Config.DashboardHourlyRollupEnabled),
	}
}

func (h *Handler) authorized(w http.ResponseWriter, r *http.Request) bool {
	if !middleware.AuthorizePanel(w, r, h.app.AdminAuthService) {
		return false
	}
	if r.Method != http.MethodGet {
		response.MethodNotAllowed(w)
		return false
	}
	return true
}

// Handle answers GET ?from_ms=&to_ms=&granularity=hour|day&time_zone=.
func (h *Handler) Handle(w http.ResponseWriter, r *http.Request) {
	h.answerRange(w, r, func(p usagemetricssvc.Params) (any, error) { return h.service.Usage(r.Context(), p) })
}

// HandleActivity answers GET ?from_ms=&to_ms=&time_zone= with one entry per hour.
func (h *Handler) HandleActivity(w http.ResponseWriter, r *http.Request) {
	h.answerRange(w, r, func(p usagemetricssvc.Params) (any, error) { return h.service.Activity(r.Context(), p) })
}

// HandleFailures answers GET ?from_ms=&to_ms= with failed requests by HTTP status.
func (h *Handler) HandleFailures(w http.ResponseWriter, r *http.Request) {
	h.answerRange(w, r, func(p usagemetricssvc.Params) (any, error) {
		return h.service.Failures(r.Context(), p.FromMS, p.ToMS, time.Now().UnixMilli())
	})
}

func (h *Handler) answerRange(w http.ResponseWriter, r *http.Request, answer func(usagemetricssvc.Params) (any, error)) {
	if !h.authorized(w, r) {
		return
	}
	params, err := parseParams(r.URL.Query())
	if err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	result, err := answer(params)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, usagemetricssvc.ErrInvalidRange) {
			status = http.StatusBadRequest
		}
		response.Error(w, status, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

// HandleLive answers which accounts served requests in the last 30 minutes.
func (h *Handler) HandleLive(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(w, r) {
		return
	}
	result, err := h.service.Live(r.Context(), time.Now().UnixMilli())
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, result)
}

func parseParams(query url.Values) (usagemetricssvc.Params, error) {
	fromMS, fromErr := strconv.ParseInt(query.Get("from_ms"), 10, 64)
	toMS, toErr := strconv.ParseInt(query.Get("to_ms"), 10, 64)
	if fromErr != nil || toErr != nil {
		return usagemetricssvc.Params{}, errors.New("from_ms and to_ms must be integers")
	}
	granularity := query.Get("granularity")
	if granularity != "" && granularity != "hour" && granularity != "day" {
		return usagemetricssvc.Params{}, errors.New("granularity must be hour or day")
	}
	// LoadLocation reads "" as UTC and "Local" as this server's zone.
	location, err := time.LoadLocation(query.Get("time_zone"))
	if err != nil {
		return usagemetricssvc.Params{}, errors.New("time_zone is unknown")
	}
	return usagemetricssvc.Params{FromMS: fromMS, ToMS: toMS, Granularity: granularity, Location: location}, nil
}
