package main

import (
	"context"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/derivedmaintenance"
)

func attachDerivedMaintenance(ctx context.Context, appCtx *app.Context, dbPath string) *derivedmaintenance.Service {
	awaitRecovery := middleware.IsProcessSelfUpdateHoldActive()
	service := derivedmaintenance.New(ctx, derivedmaintenance.Options{
		DB: appCtx.Store.SQLDB(), DBPath: dbPath, Collector: appCtx.Collector,
		ArchiveActive: appCtx.UsageService.ArchiveConflictsWithDatabaseMaintenance,
		AwaitRecovery: awaitRecovery, StartupDelay: derivedmaintenance.DefaultStartupDelay,
		RequireStartupReady: true,
	})
	appCtx.DerivedMaintenance = service
	if awaitRecovery && appCtx.UpdateCheckService != nil {
		appCtx.UpdateCheckService.WithActivationSettledHook(service.RecoverySettled)
	}
	return service
}
