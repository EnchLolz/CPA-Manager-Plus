package system

import (
	"errors"
	"log"
	"net/http"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/derivedmaintenance"
)

type Handler struct {
	App *app.Context
}

type dataMigrationStatus struct {
	Name          string `json:"name"`
	Status        string `json:"status"`
	LastEventID   int64  `json:"lastEventId"`
	TargetEventID int64  `json:"targetEventId"`
	ProcessedRows int64  `json:"processedRows"`
	ChangedRows   int64  `json:"changedRows"`
	AppliedRows   int64  `json:"appliedRows"`
	StartedAtMS   int64  `json:"startedAtMs,omitempty"`
	UpdatedAtMS   int64  `json:"updatedAtMs"`
	FinishedAtMS  int64  `json:"finishedAtMs,omitempty"`
}

type databaseMaintenanceScopeStatus struct {
	DatabaseMaintenance any                                 `json:"databaseMaintenance"`
	HistoricalBackfill  *model.HistoricalBackfillStatusView `json:"historicalBackfill,omitempty"`
}

func (h *Handler) Info(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		response.MethodNotAllowed(w)
		return
	}
	info, err := h.App.SetupService.Info(r.Context())
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, info)
}

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		response.MethodNotAllowed(w)
		return
	}
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}
	databaseMaintenance, err := h.databaseMaintenance(r)
	if err != nil {
		log.Printf("read database maintenance status: %v", err)
		response.Error(w, http.StatusInternalServerError, errors.New("database maintenance status unavailable"))
		return
	}
	var historicalBackfill *model.HistoricalBackfillStatusView
	if h.App.Store != nil && h.App.Store.SQLDB() != nil {
		backfillRec, found, backfillErr := upgradebackfill.New(h.App.Store.SQLDB()).Get(r.Context())
		if backfillErr != nil {
			log.Printf("read historical backfill status: %v", backfillErr)
			response.Error(w, http.StatusInternalServerError, errors.New("historical backfill status unavailable"))
			return
		}
		if found {
			view := backfillRec.ToStatusView()
			historicalBackfill = &view
		}
	}
	if r.URL.Query().Get("scope") == "database-maintenance" {
		response.JSON(w, http.StatusOK, databaseMaintenanceScopeStatus{
			DatabaseMaintenance: databaseMaintenance,
			HistoricalBackfill:  historicalBackfill,
		})
		return
	}
	events, deadLetters, err := h.App.UsageService.Counts(r.Context())
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	status := h.App.CollectorService.Status()
	status.DeadLetters = deadLetters
	migration, err := h.App.Store.UsageCacheAccountingMigrationState(r.Context())
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	payload := map[string]any{
		"service":     h.App.ServiceID,
		"dbPath":      h.App.Config.DBPath,
		"events":      events,
		"deadLetters": deadLetters,
		"collector":   status,
		"dataMigration": dataMigrationStatus{
			Name:          migration.Name,
			Status:        migration.Status,
			LastEventID:   migration.LastEventID,
			TargetEventID: migration.TargetEventID,
			ProcessedRows: migration.ProcessedRows,
			ChangedRows:   migration.ChangedRows,
			AppliedRows:   migration.AppliedRows,
			StartedAtMS:   migration.StartedAtMS,
			UpdatedAtMS:   migration.UpdatedAtMS,
			FinishedAtMS:  migration.FinishedAtMS,
		},
		"databaseMaintenance": databaseMaintenance,
	}
	if h.App.DatabaseMaintenance != nil {
		payload["database"] = h.App.DatabaseMaintenance.Snapshot()
	}
	if historicalBackfill != nil {
		payload["historicalBackfill"] = historicalBackfill
	}
	response.JSON(w, http.StatusOK, payload)
}

func (h *Handler) databaseMaintenance(r *http.Request) (derivedmaintenance.Status, error) {
	if h.App.DerivedMaintenance != nil {
		return h.App.DerivedMaintenance.Status(r.Context())
	}
	if h.App.Store == nil {
		return derivedmaintenance.Status{}, errors.New("database store is unavailable")
	}
	plan, err := sqliterepo.ReadDerivedMaintenancePlan(r.Context(), h.App.Store.SQLDB())
	execution := derivedmaintenance.Execution{
		State: "idle", Eligibility: "manual_recommended",
		OnlineEligibleCount: len(plan.OnlineIndexes), OfflineOnlyCount: plan.OfflineOnlyCount,
	}
	if plan.Status.Required && len(plan.OnlineIndexes) == 0 {
		execution.State, execution.Eligibility = "offline_only", "offline_only"
		execution.BlockedReasonCode = "offline_only_items"
	}
	return derivedmaintenance.Status{DerivedMaintenanceStatus: plan.Status, Execution: execution}, err
}
