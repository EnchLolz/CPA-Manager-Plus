package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/buildinfo"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	accountactionsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/accountaction"
	adminauthsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	apikeyaliassvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/apikeyalias"
	automationsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/automation"
	bootstrapsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/bootstrap"
	codexinspectionsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/codexinspection"
	collectorsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	cpaupdatesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaupdate"
	credentiallineagesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/credentiallineage"
	dashboardsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/dashboard"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/derivedmaintenance"
	managerconfigsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	modelpricesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/modelprice"
	monitoringsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/monitoring"
	panelsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/panel"
	proxysvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/proxy"
	quotasnapshotsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/quotasnapshot"
	setupsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/setup"
	updatechecksvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/updatecheck"
	usagesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type AutomationRuntimeService interface {
	Reload(ctx context.Context) error
}

type QuotaCooldownRecoveryService interface {
	RecoverOwnedCooldown(ctx context.Context, authFileName string, authIndex string, provider string, expected *model.QuotaCooldownRecoveryExpectation) (bool, error)
}

type DatabaseMaintenanceStatusProvider interface {
	Snapshot() sqliterepo.WALMaintenanceSnapshot
}

var defaultPreActivateFenceTimeout = 15 * time.Second

type Context struct {
	UpdateCheckService *updatechecksvc.Service
	CPAUpdateService   *cpaupdatesvc.Service
	Config             config.Config
	Store              *store.Store
	Collector          *collector.Manager

	StartedAt int64
	ServiceID string
	Bootstrap bootstrapsvc.Result

	SetupService                   *setupsvc.Service
	AdminAuthService               *adminauthsvc.Service
	ManagerConfigService           *managerconfigsvc.Service
	CollectorService               *collectorsvc.Service
	UsageService                   *usagesvc.Service
	DashboardService               *dashboardsvc.Service
	CodexInspectionService         *codexinspectionsvc.Service
	MonitoringService              *monitoringsvc.Service
	QuotaSnapshotService           *quotasnapshotsvc.Service
	ModelPriceService              *modelpricesvc.Service
	APIKeyAliasService             *apikeyaliassvc.Service
	AccountActionService           *accountactionsvc.Service
	AccountProcessingPolicyService *automationsvc.Service
	AuthFileMutationCoordinator    *cpaauthfiles.MutationCoordinator
	QuotaCooldownRecoveryService   QuotaCooldownRecoveryService
	ProxyService                   *proxysvc.Service
	PanelService                   *panelsvc.Service
	AutomationRuntimeService       AutomationRuntimeService
	DatabaseMaintenance            DatabaseMaintenanceStatusProvider
	DerivedMaintenance             *derivedmaintenance.Service
	CredentialLineageService       *credentiallineagesvc.Service
	CredentialHistoryWake          func()
	UpgradeAPIKeys                 func(w http.ResponseWriter, r *http.Request, resource string)
}

func FromExisting(
	cfg config.Config,
	st *store.Store,
	collectorManager *collector.Manager,
	startedAt int64,
	embeddedPanel fs.FS,
	modelPriceSyncURL *string,
	openRouterModelPriceSyncURL *string,
	serviceID string,
	automationRuntimeService ...AutomationRuntimeService,
) *Context {
	return fromExisting(
		cfg,
		st,
		collectorManager,
		startedAt,
		embeddedPanel,
		nil,
		modelPriceSyncURL,
		openRouterModelPriceSyncURL,
		serviceID,
		automationRuntimeService...,
	)
}

func FromExistingWithModelsDev(
	cfg config.Config,
	st *store.Store,
	collectorManager *collector.Manager,
	startedAt int64,
	embeddedPanel fs.FS,
	modelsDevModelPriceSyncURL *string,
	modelPriceSyncURL *string,
	openRouterModelPriceSyncURL *string,
	serviceID string,
	automationRuntimeService ...AutomationRuntimeService,
) *Context {
	return fromExisting(
		cfg,
		st,
		collectorManager,
		startedAt,
		embeddedPanel,
		modelsDevModelPriceSyncURL,
		modelPriceSyncURL,
		openRouterModelPriceSyncURL,
		serviceID,
		automationRuntimeService...,
	)
}

func fromExisting(
	cfg config.Config,
	st *store.Store,
	collectorManager *collector.Manager,
	startedAt int64,
	embeddedPanel fs.FS,
	modelsDevModelPriceSyncURL *string,
	modelPriceSyncURL *string,
	openRouterModelPriceSyncURL *string,
	serviceID string,
	automationRuntimeService ...AutomationRuntimeService,
) *Context {
	var runtimeService AutomationRuntimeService
	if len(automationRuntimeService) > 0 {
		runtimeService = automationRuntimeService[0]
	}
	collectorService := collectorsvc.New(collectorManager)
	managerConfigService := managerconfigsvc.New(cfg, st, collectorService)
	accountProcessingPolicyService := automationsvc.New(cfg, st)
	usageImportBaseDir := strings.TrimSpace(cfg.DataDir)
	if usageImportBaseDir == "" {
		usageImportBaseDir = filepath.Dir(cfg.DBPath)
	}
	usageArchiveDir := strings.TrimSpace(cfg.UsageArchiveDir)
	if usageArchiveDir == "" {
		usageArchiveDir = filepath.Join(usageImportBaseDir, "usage-archives")
	}
	usageService := usagesvc.New(st, usagesvc.WithImportSessions(usagesvc.ImportSessionConfig{
		Directory:      filepath.Join(usageImportBaseDir, "usage-imports"),
		ChunkSizeBytes: cfg.UsageImportChunkBytes,
		DiskQuotaBytes: cfg.UsageImportDiskQuotaBytes,
		MaxSessions:    cfg.UsageImportMaxSessions,
		TTL:            cfg.UsageImportSessionTTL,
	}), usagesvc.WithArchive(usagesvc.ArchiveConfig{
		Directory:             usageArchiveDir,
		AggregateReadsEnabled: cfg.DashboardHourlyRollupEnabled,
	}))
	authFileMutationCoordinator := cpaauthfiles.NewMutationCoordinator()
	var credentialLineageService *credentiallineagesvc.Service
	if st != nil && st.CredentialLineage != nil {
		credentialLineageService = credentiallineagesvc.New(st.CredentialLineage, time.Now)
	}
	updateCheckService := updatechecksvc.New(st, buildinfo.Version, buildinfo.SourceCommit, os.Getenv("CPAMP_UPDATE_CHECK_ENABLED") != "false")
	updateCheckService.SetCurrentSchemaGeneration(sqliterepo.CurrentSchemaGeneration)
	preActivateFenceTimeout := defaultPreActivateFenceTimeout
	updateCheckService.SetPreActivateFence(func(ctx context.Context) (func(), error) {
		if ctx == nil {
			ctx = context.Background()
		}
		middleware.EngageProcessTrialHold()
		release := func() {
			middleware.ReleaseProcessTrialHold()
		}
		fenceCtx := ctx
		var cancel context.CancelFunc
		if deadline, hasDeadline := fenceCtx.Deadline(); !hasDeadline || time.Until(deadline) > preActivateFenceTimeout {
			fenceCtx, cancel = context.WithTimeout(fenceCtx, preActivateFenceTimeout)
			defer cancel()
		}
		if collectorManager != nil {
			if err := collectorManager.QuiesceForTrialHold(fenceCtx); err != nil {
				release()
				return nil, err
			}
		}
		if err := middleware.WaitOtherInflightMutations(fenceCtx); err != nil {
			release()
			return nil, err
		}
		return release, nil
	})
	if statePath := updatechecksvc.ActivationStatePathForDB(cfg.DBPath); statePath != "" {
		updateCheckService.SetActivationStatePath(statePath)
	}
	if collectorManager != nil {
		updateCheckService.SetCollectorInfo(func() updatechecksvc.CollectorActivationInfo {
			st := collectorManager.Status()
			rtCfg, active := collectorManager.ActiveRuntimeConfig()
			info := updatechecksvc.CollectorActivationInfo{
				Mode:    strings.TrimSpace(st.Mode),
				Running: st.Collector == "running" || st.Collector == "starting",
			}
			if active && rtCfg.RetentionBudgetVerified && rtCfg.RetentionBudgetMS > 0 {
				info.RetentionMS = rtCfg.RetentionBudgetMS
				info.RetentionKnown = true
			}
			return info
		})
	}
	runPreSlotSnapshot := func(ctx context.Context, targetVersion string, onPhase func(string)) (string, int, error) {
		if st == nil || st.SQLDB() == nil {
			return "", 0, errors.New("database store is unavailable")
		}
		dbPath := strings.TrimSpace(cfg.DBPath)
		lowerDB := strings.ToLower(dbPath)
		if dbPath == "" || dbPath == ":memory:" || strings.HasPrefix(lowerDB, "file::memory:") || strings.Contains(lowerDB, "mode=memory") {
			return "", 0, errors.New("on-disk database path is unavailable")
		}
		absDBPath, err := filepath.Abs(dbPath)
		if err != nil {
			return "", 0, fmt.Errorf("resolve database path: %w", err)
		}
		absDBPath = filepath.Clean(absDBPath)
		dataKeyPath := strings.TrimSpace(cfg.DataKeyPath)
		if dataKeyPath == "" {
			dataKeyPath = filepath.Join(filepath.Dir(absDBPath), "data.key")
		}
		backupsDir := filepath.Join(filepath.Dir(absDBPath), "backups")
		snapshotDir := filepath.Join(
			backupsDir,
			fmt.Sprintf(
				"pre-slot-%s-to-%s-%s",
				sanitizeSnapshotVersionSegment(buildinfo.Version),
				sanitizeSnapshotVersionSegment(targetVersion),
				time.Now().UTC().Format("20060102T150405.000000000Z"),
			),
		)
		if err := sqliterepo.CreateOnlineSnapshotWithProgress(ctx, st.SQLDB(), absDBPath, dataKeyPath, snapshotDir, onPhase); err != nil {
			return "", 0, err
		}
		if err := sqliterepo.PrunePreSlotSnapshots(backupsDir, 2, snapshotDir); err != nil {
			return "", 0, err
		}
		return snapshotDir, sqliterepo.CurrentSchemaGeneration, nil
	}
	updateCheckService.SetPreSlotSnapshot(func(ctx context.Context, targetVersion string) (string, int, error) {
		return runPreSlotSnapshot(ctx, targetVersion, nil)
	})
	updateCheckService.SetPreSlotSnapshotWithProgress(runPreSlotSnapshot)
	proxyService := proxysvc.NewWithMutationCoordinator(
		managerConfigService,
		authFileMutationCoordinator,
		st,
	)
	return &Context{
		UpdateCheckService:   updateCheckService,
		Config:               cfg,
		Store:                st,
		Collector:            collectorManager,
		StartedAt:            startedAt,
		ServiceID:            serviceID,
		AdminAuthService:     adminauthsvc.New(cfg, st),
		SetupService:         setupsvc.New(cfg, st, collectorService, managerConfigService, startedAt, serviceID),
		ManagerConfigService: managerConfigService,
		CollectorService:     collectorService,
		UsageService:         usageService,
		DashboardService:     dashboardsvc.New(st, cfg.DashboardHourlyRollupEnabled),
		CodexInspectionService: codexinspectionsvc.NewWithOptions(
			st,
			managerConfigService,
			codexinspectionsvc.ServiceOptions{AuthFileMutationCoordinator: authFileMutationCoordinator},
		),
		MonitoringService:    monitoringsvc.New(st, cfg.DashboardHourlyRollupEnabled),
		QuotaSnapshotService: quotasnapshotsvc.New(st),
		ModelPriceService:    modelpricesvc.NewMultiSourceWithModelsDev(st, modelsDevModelPriceSyncURL, modelPriceSyncURL, openRouterModelPriceSyncURL, managerConfigService),
		APIKeyAliasService:   apikeyaliassvc.New(st),
		AccountActionService: accountactionsvc.NewWithMutationCoordinator(
			st,
			managerConfigService,
			authFileMutationCoordinator,
		),
		AccountProcessingPolicyService: accountProcessingPolicyService,
		AuthFileMutationCoordinator:    authFileMutationCoordinator,
		ProxyService:                   proxyService,
		PanelService:                   panelsvc.NewWithEdgeAuth(cfg.PanelPath, embeddedPanel, cfg.EdgeAuthSameOriginCookies),
		AutomationRuntimeService:       runtimeService,
		CredentialLineageService:       credentialLineageService,
	}
}

func sanitizeSnapshotVersionSegment(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), ".-")
	if out == "" {
		return "unknown"
	}
	return out
}
