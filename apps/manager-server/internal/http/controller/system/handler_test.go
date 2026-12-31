package system

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradebackfill"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	collectorsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	usagesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func systemHandlerForTest(t *testing.T) (*Handler, *store.Store, string) {
	t.Helper()
	const adminKey = "cpamp_system_status_test_admin_key"
	dbPath := filepath.Join(t.TempDir(), "system-status.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cred, err := security.NewAdminCredential(adminKey, "test")
	if err != nil {
		t.Fatalf("create admin credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), cred); err != nil {
		t.Fatalf("save admin credential: %v", err)
	}

	cfg := config.Config{DBPath: dbPath}
	manager := collector.NewManager(cfg, st)
	h := &Handler{App: &app.Context{
		ServiceID:        "cpamp",
		Config:           cfg,
		Store:            st,
		AdminAuthService: adminauth.New(cfg, st),
		CollectorService: collectorsvc.New(manager),
		UsageService:     usagesvc.New(st),
	}}
	return h, st, adminKey
}

func TestSystemStatusHistoricalBackfillVisibility(t *testing.T) {
	h, st, adminKey := systemHandlerForTest(t)

	requestStatus := func(target string) map[string]json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		rec := httptest.NewRecorder()
		h.Status(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%s)", target, rec.Code, rec.Body.String())
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode GET %s: %v", target, err)
		}
		return body
	}

	t.Run("omits historicalBackfill when absent", func(t *testing.T) {
		full := requestStatus("/status")
		if _, found := full["historicalBackfill"]; found {
			t.Fatalf("expected historicalBackfill omitted on full /status, got %s", full["historicalBackfill"])
		}
		scoped := requestStatus("/status?scope=database-maintenance")
		if len(scoped) != 1 || scoped["databaseMaintenance"] == nil {
			t.Fatalf("unexpected scoped payload when backfill absent: %+v", scoped)
		}
		if _, found := scoped["historicalBackfill"]; found {
			t.Fatalf("expected historicalBackfill omitted on scoped /status, got %s", scoped["historicalBackfill"])
		}
	})

	t.Run("includes historicalBackfill when running and completed without leaking host sourcePath", func(t *testing.T) {
		startedAt := int64(1_770_000_001_000)
		tx, err := st.SQLDB().BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatalf("begin backfill seed: %v", err)
		}
		if err := upgradebackfill.InitTx(context.Background(), tx, model.UpgradeHistoricalBackfill{
			Status:                 model.UpgradeBackfillStatusRunning,
			SourcePath:             "/secret/legacy/host/usage.sqlite",
			SourceDBSHA256:         strings.Repeat("a", 64),
			SourceFingerprint:      "fp-status-test",
			HotWindowMS:            7 * 86_400_000,
			HotCutoffTimestampMS:   1_770_000_000_000,
			SourceMinEventID:       1,
			SourceMaxEventID:       100,
			CursorSourceEventID:    40,
			TotalSourceEvents:      100,
			HotCopiedEvents:        20,
			BackfilledEvents:       30,
			SkippedDuplicateEvents: 2,
			StartedAtMS:            &startedAt,
			UpdatedAtMS:            startedAt + 5000,
		}); err != nil {
			_ = tx.Rollback()
			t.Fatalf("seed backfill record: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit backfill seed: %v", err)
		}

		for _, endpoint := range []string{"/status", "/status?scope=database-maintenance"} {
			body := requestStatus(endpoint)
			raw, ok := body["historicalBackfill"]
			if !ok {
				t.Fatalf("expected historicalBackfill in %s response", endpoint)
			}
			if strings.Contains(string(raw), "/secret/legacy/host") {
				t.Fatalf("%s historicalBackfill leaked sourcePath: %s", endpoint, raw)
			}
			var view model.HistoricalBackfillStatusView
			if err := json.Unmarshal(raw, &view); err != nil {
				t.Fatalf("decode historicalBackfill from %s: %v", endpoint, err)
			}
			if view.Status != model.UpgradeBackfillStatusRunning ||
				view.TotalEvents != 100 ||
				view.HotCopiedEvents != 20 ||
				view.CopiedEvents != 50 ||
				view.SkippedDuplicates != 2 ||
				view.Percent != 50 ||
				view.CanRemoveSourceMount {
				t.Fatalf("%s view = %+v", endpoint, view)
			}
		}

		pausedAt := int64(1_770_000_010_000)
		if err := upgradebackfill.New(st.SQLDB()).MarkPaused(context.Background(), "source mount temporarily unavailable", pausedAt); err != nil {
			t.Fatalf("mark paused: %v", err)
		}
		for _, endpoint := range []string{"/status", "/status?scope=database-maintenance"} {
			body := requestStatus(endpoint)
			var view model.HistoricalBackfillStatusView
			if err := json.Unmarshal(body["historicalBackfill"], &view); err != nil {
				t.Fatalf("decode paused historicalBackfill from %s: %v", endpoint, err)
			}
			if view.Status != model.UpgradeBackfillStatusPaused ||
				view.LastError != "source mount temporarily unavailable" ||
				view.CanRemoveSourceMount {
				t.Fatalf("%s paused view = %+v", endpoint, view)
			}
		}

		completedAt := int64(1_770_000_020_000)
		if err := upgradebackfill.New(st.SQLDB()).MarkCompleted(context.Background(), completedAt, completedAt); err != nil {
			t.Fatalf("mark completed: %v", err)
		}
		for _, endpoint := range []string{"/status", "/status?scope=database-maintenance"} {
			body := requestStatus(endpoint)
			var view model.HistoricalBackfillStatusView
			if err := json.Unmarshal(body["historicalBackfill"], &view); err != nil {
				t.Fatalf("decode completed historicalBackfill from %s: %v", endpoint, err)
			}
			if view.Status != model.UpgradeBackfillStatusCompleted ||
				view.Percent != 100 ||
				!view.CanRemoveSourceMount ||
				view.CompletedAtMS == nil ||
				view.VerifiedAtMS == nil {
				t.Fatalf("%s completed view = %+v", endpoint, view)
			}
		}
	})
}
