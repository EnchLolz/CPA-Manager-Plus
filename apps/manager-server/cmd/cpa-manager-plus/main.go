package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	httppprof "net/http/pprof"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/cpaidentityinventory"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/credentialdeletemutation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identitymutation"
	identityprojectionapp "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityprojection"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityreconcile"
	usageapp "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityusage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/buildinfo"

	identityusagerepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityusage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/adminreset"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/adoptlegacy"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/cpaconnection"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/cpaexport"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/derivedmaintenance"
	legacyartifactcommand "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/legacyartifact"
	legacypreflightcommand "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/legacypreflight"
	lineagecommand "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/lineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/managerdatabundle"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/managerdatasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/restorepremigrate"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/runtimeconfig"
	upgradecommand "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/upgrade"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/command/usagecompact"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	identitystoreports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identitystore"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/upgradeoperation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	bootstrapservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/bootstrapdiscovery"
	codexinspectionservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/codexinspection"
	collectorservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	cpaupdateservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaupdate"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	runtimeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/runtime"
	updatecheckservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/updatecheck"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/usagemetrics"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/worker"
)

func main() {
	if handled, err := writeVersion(os.Args[1:], os.Stdout); handled {
		if err != nil {
			log.Printf("write version: %v", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "access":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := runAccess(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Print(err)
				os.Exit(1)
			}
			return
		case "initialize":
			if len(os.Args) == 3 && (os.Args[2] == "--help" || os.Args[2] == "-h") {
				fmt.Fprintln(os.Stdout, "Usage: cpamp initialize\nAdmit the real Fresh Manager store and print one short-lived Bootstrap fragment handoff to this host caller, then exit. Existing Fresh operations resume without resetting Admin. Stop the writable service before reissue/resume; the initial read-only listener may remain running. No service-log credential delivery. Unknown/legacy sources remain blocked.")
				return
			}
			if len(os.Args) != 2 {
				log.Fatal("Usage: cpamp initialize")
			}
			if err := runFreshInitialize(context.Background(), os.Stdout); err != nil {
				log.Print(freshInitializeErrorMessage(err))
				os.Exit(1)
			}
			return
		case "adopt-v1-data":
			if err := adoptlegacy.Run(context.Background(), os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Fatal(err)
			}
			return
		case "legacy-preflight":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := legacypreflightcommand.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				if legacypreflightcommand.IsHelp(err) {
					return
				}
				log.Printf("legacy preflight: %v", err)
				os.Exit(1)
			}
			return
		case "legacy-writer-artifact":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := legacyartifactcommand.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				if legacyartifactcommand.IsHelp(err) {
					return
				}
				log.Printf("verify legacy writer artifact: %v", err)
				os.Exit(1)
			}
			return
		case "reset-admin-key", "reset-admin-password":
			if err := adminreset.Run(context.Background(), os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("reset admin key: %v", err)
				os.Exit(1)
			}
			return
		case "cleanup-derived":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := derivedmaintenance.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("cleanup derived data: %v", err)
				os.Exit(1)
			}
			return
		case "repair-usage-hourly-identity":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := derivedmaintenance.RunRepairHourlyIdentity(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("repair usage hourly identity: %v", err)
				os.Exit(1)
			}
			return
		case "compact-usage":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := usagecompact.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				if usagecompact.IsHelp(err) {
					return
				}
				log.Printf("compact usage database: %v", err)
				os.Exit(1)
			}
			return
		case "lineage":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := lineagecommand.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				if lineagecommand.IsHelp(err) {
					return
				}
				log.Printf("manage credential lineage: %v", err)
				os.Exit(lineagecommand.ExitCode(err))
			}
			return
		case "store-cpa-connection":
			if err := cpaconnection.Run(context.Background(), os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("store CPA connection: %v", err)
				os.Exit(1)
			}
			return
		case "export-cpa-management-key":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := cpaexport.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("export CPA management key: %v", err)
				os.Exit(1)
			}
			return
		case "manager-data-snapshot":
			if err := runManagerDataSnapshotCommand(os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("manage Manager data snapshot: %v", err)
				os.Exit(1)
			}
			return
		case "restore-pre-migrate":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := restorepremigrate.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				if restorepremigrate.IsHelp(err) {
					return
				}
				log.Printf("restore pre-migrate snapshot: %v", err)
				os.Exit(1)
			}
			return
		case "manager-data-bundle":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := managerdatabundle.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("manage Manager data bundle: %v", err)
				os.Exit(1)
			}
			return
		case "sanitize-runtime-config":
			if err := runtimeconfig.Run(os.Args[2:], os.Stdout, os.Stderr); err != nil {
				log.Printf("sanitize runtime config: %v", err)
				os.Exit(1)
			}
			return
		case "upgrade":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := upgradecommand.Run(ctx, os.Args[2:], os.Stdout, os.Stderr); err != nil {
				if upgradecommand.IsHelp(err) {
					return
				}
				code := upgradecommand.ExitCode(err)
				// A blocked preflight and a subcommand that already wrote its
				// own failure to stderr both carry the operator's text; logging
				// them here too would print the same reason twice. Every other
				// failure reaches this log path, so nothing is suppressed.
				if !errors.Is(err, upgradecommand.ErrBlocked) &&
					!errors.Is(err, upgradecommand.ErrReported) {
					log.Printf("upgrade: %v", err)
				}
				os.Exit(code)
			}
			return
		}
	}
	runServer()
}

func startupPreflightTimeout() (time.Duration, error) {
	envKey := "CPAMP_PREFLIGHT_TIMEOUT"
	value := strings.TrimSpace(os.Getenv(envKey))
	if value == "" {
		envKey = "CPA_MANAGER_PREFLIGHT_TIMEOUT"
		value = strings.TrimSpace(os.Getenv(envKey))
	}
	if value == "" {
		return 2 * time.Minute, nil
	}
	timeout, err := time.ParseDuration(value)
	if err != nil || timeout <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration, for example 2m or 5m", envKey)
	}
	return timeout, nil
}

func writeVersion(args []string, stdout io.Writer) (bool, error) {
	if len(args) != 1 || (args[0] != "-v" && args[0] != "--version") {
		return false, nil
	}
	_, err := fmt.Fprintln(stdout, buildinfo.Version)
	return true, err
}

func runManagerDataSnapshotCommand(args []string, stdout io.Writer, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return managerdatasnapshot.Run(ctx, args, stdout, stderr)
}

func runServer() {
	runServerWithOptions(legacypreflight.Options{})
}

func runServerWithOptions(options legacypreflight.Options) {
	log.Print(buildinfo.StartupLine())
	inspectionTimeout, err := startupPreflightTimeout()
	if err != nil {
		log.Fatalf("configure startup inspection: %v", err)
	}
	cfg, err := config.LoadForInspection()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	configPath, err := config.InspectionConfigPath()
	if err != nil {
		log.Fatalf("resolve inspection config: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	paths := sqliterepo.InspectionPaths{
		Database: cfg.DBPath, Config: configPath, DataKey: cfg.DataKeyPath, Archives: cfg.UsageArchiveDir,
	}
	// The Upgrade operation row is the one explicit admission input beyond the
	// schema classification. It is read read-only, before any store is opened.
	if options.UpgradeAdmission == nil {
		options.UpgradeAdmission = legacypreflight.DatabaseUpgradeAdmission{
			DatabasePath: cfg.DBPath,
			DataKey:      cfg.DataKey,
			DataKeyPath:  cfg.DataKeyPath,
		}
	}
	// The listener comes up before product/data mutation. Discovery starts
	// unavailable, then switches only to current read-only evidence: missing-DB
	// inventory for Fresh/partial sources, or a bounded rollback-mode SQLite
	// read snapshot for an existing database.
	startupHandler := newStartupHTTPHandler(bootstrapdiscovery.Unavailable())
	if cfg.EdgeAuthSameOriginCookies {
		startupHandler.readOnlyShell = httpapi.BootstrapWebHandlerWithEdgeAuth(true)
	}
	trialHoldHandler, releaseTrialHoldProcessGate := newTrialHoldServerHandler(startupHandler)
	defer releaseTrialHoldProcessGate()
	var listener net.Listener
	if rawFD := strings.TrimSpace(os.Getenv("CPAMP_MANAGER_LISTEN_FD")); cfg.IsLinuxUserExternal() && rawFD != "" {
		fd, parseErr := strconv.Atoi(rawFD)
		if parseErr != nil || fd < 3 {
			log.Fatalf("http listen: invalid CPAMP_MANAGER_LISTEN_FD %q", rawFD)
		}
		f := os.NewFile(uintptr(fd), "manager-http")
		if f == nil {
			log.Fatalf("http listen: unusable CPAMP_MANAGER_LISTEN_FD %d", fd)
		}
		listener, err = net.FileListener(f)
		_ = f.Close()
	} else {
		listener, err = net.Listen("tcp", cfg.HTTPAddr)
	}
	if err != nil {
		log.Fatalf("http listen: %v", err)
	}
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           trialHoldHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	defer func() { _ = server.Close() }()
	serverResult := make(chan error, 1)
	log.Printf("cpamp listening on %s", listener.Addr())
	go serveHTTPServer(server, listener, stop, serverResult)
	// A Fresh store can only have been admitted by the bounded host command.
	// Retain that ownership through this service incarnation and bypass every
	// historical bootstrap/setup/collector/lifecycle side effect.
	if freshMarkerPresent(paths.Database) {
		opened, openErr := serveExistingFresh(ctx, cfg, paths, startupHandler)
		if openErr == nil {
			defer func() { _ = opened.Close() }()
			waitForFreshShutdown(ctx, server, serverResult, startupHandler, nil, opened)
			return
		}
		// A competing host initializer may still hold this exact admission.
		// Keep discovery unavailable and retry ownership validation after it
		// releases the fence; never project this Fresh store as a legacy source.
		await := startFreshStoreAwaiter(ctx, cfg, paths, startupHandler, openErr)
		defer await.Close()
		waitForFreshShutdown(ctx, server, serverResult, startupHandler, await, nil)
		return
	}
	if cfg.EmbeddedRuntimeConfigured() {
		tokenSource := runtimeservice.NewFileRuntimeTokenSource(cfg.RuntimeTokenFile)
		startupHandler.SetUpgradeArtifact(runtimeservice.NewArtifactClientWithTokenSource(cfg.RuntimeURL, tokenSource))
	}

	if !options.Initialize {
		if _, statErr := os.Lstat(paths.Database); os.IsNotExist(statErr) {
			startupHandler.EnableReadOnlyDiscovery(paths, options, inspectionTimeout)
			await := startFreshStoreAwaiter(ctx, cfg, paths, startupHandler, nil)
			defer await.Close()
			log.Printf("Manager source has no database; serving read-only Bootstrap discovery pending a later authorized initializer")
			waitForFreshShutdown(ctx, server, serverResult, startupHandler, await, nil)
			return
		}
	}

	inspectionCtx, cancelInspection := context.WithTimeout(ctx, inspectionTimeout)
	databaseLock, err := legacypreflight.AdmitStartup(inspectionCtx, paths, options)
	cancelInspection()
	if err != nil {
		log.Printf("Manager writable startup is not authorized; keeping read-only discovery available: %v", err)
		startupHandler.EnableReadOnlyDiscovery(paths, options, inspectionTimeout)
		waitForReadOnlyStartup(ctx, server, serverResult)
		return
	}
	defer func() {
		if err := databaseLock.Close(); err != nil {
			log.Print("close manager database process lock failed")
		}
	}()
	// An unfinished Upgrade operation admits the source only for the Upgrade
	// surface: Bootstrap discovery status reads, the read-only shell and the
	// Upgrade authentication leaf. Console, Key workspace, gateway
	// configuration and model traffic stay closed until the operation is
	// recorded complete.
	if databaseLock.Surface() == legacypreflight.SurfaceUpgradeOnly {
		if err := databaseLock.Close(); err != nil {
			log.Printf("close upgrade admission fence: %v", err)
		}
		// The projection is the inspection this admission was granted on. The
		// copied store is a v2 WAL database, which the rollback-mode discovery
		// snapshot refuses; re-inspecting it here would hide the source behind
		// "observation unavailable" and strand the one surface that can finish
		// the operation. The report is the same fenced evidence startup already
		// acted on, and the projection itself stays the bounded public contract.
		startupHandler.EnableAdmittedDiscovery(paths, options, inspectionTimeout, databaseLock.Report)
		if databaseLock.UpgradeReason != "" {
			log.Printf("Upgrade operation %s is unfinished (reason %s); serving only the Upgrade surface",
				databaseLock.UpgradeStage, databaseLock.UpgradeReason)
		} else {
			log.Printf("Upgrade operation %s is unfinished; serving only the Upgrade surface", databaseLock.UpgradeStage)
		}
		waitForReadOnlyStartup(ctx, server, serverResult)
		return
	}
	// Admission permits writes, not a Bootstrap Completed transition. Revoke
	// the pre-write observation before config/key/store initialization can make
	// it stale. Phase4-01 has no qualified post-write discovery authority.
	startupHandler.BeginWritableStartup()
	// Defaults are created only after the source has passed fenced admission.
	// Fatalf exits without running defers; release/rollback admission explicitly
	// on initialization errors before a database has been opened successfully.
	failStartup := func(format string, args ...any) {
		if err := databaseLock.Close(); err != nil {
			log.Printf("close failed startup admission: %v", err)
		}
		log.Fatalf(format, args...)
	}
	loadedConfig, err := config.Load()
	if err != nil {
		failStartup("load admitted config: %v", err)
	}
	if loadedConfig.DBPath != cfg.DBPath || loadedConfig.DataKeyPath != cfg.DataKeyPath || loadedConfig.UsageArchiveDir != cfg.UsageArchiveDir || loadedConfig.DataKey != cfg.DataKey {
		failStartup("source configuration changed before startup")
	}
	cfg = loadedConfig
	cfg.DBPath = databaseLock.DatabasePath()
	if cfg.IsLinuxUserExternal() {
		if err := verifyLinuxUserExternalDatabaseReadOnly(ctx, cfg.DBPath); err != nil {
			failStartup("validate user-external database: %v", err)
		}
	}
	// H-2: Pre-engage process write hold & startup write freeze BEFORE
	// store.Open SQLite migrations, bootstrap writes, or background workers
	// run if an unresolved post-intent slot activation or corrupt activation
	// state exists on disk.
	updatecheckservice.PreEngageActivationWriteHoldIfPending(cfg.DBPath)
	if err := sqliterepo.RequireDataKeyForInspectedConnection(
		databaseLock.ConnectionStorage,
		cfg.DataKey,
		cfg.DataKeyPath,
	); err != nil {
		failStartup("validate data key availability: %v", err)
	}
	dataKey, dataKeyCreated, err := security.LoadOrCreateDataKey(cfg.DataKey, cfg.DataKeyPath)
	if err != nil {
		failStartup("load data key: %v", err)
	}
	protector, err := security.NewProtector(dataKey)
	if err != nil {
		failStartup("initialize secret protector: %v", err)
	}
	db, err := store.Open(cfg.DBPath, protector)
	if err != nil {
		// Store.Open closes its failed SQLite handle. Release admission before
		// waiting so host-side maintenance is not blocked by diagnostics. Keep
		// the invalidated discovery unavailable and never assemble the app graph.
		if err := databaseLock.Close(); err != nil {
			log.Print("failed to close startup database admission")
		}
		log.Print("Manager store could not be opened; keeping safe not-ready diagnostics available")
		waitForReadOnlyStartup(ctx, server, serverResult)
		return
	}
	databaseLock.RetainMarker()
	defer func() {
		if err := db.Close(); err != nil {
			log.Printf("close sqlite: %v", err)
		}
	}()
	bootstrapResult, err := bootstrapservice.Run(context.Background(), cfg, db, dataKeyCreated)
	if err != nil {
		log.Fatalf("bootstrap manager server: %v", err)
	}
	log.Printf("CPAMP administrator authority loaded")
	if bootstrapResult.DataKeyCreated {
		log.Printf("CPAMP data key created at %s", cfg.DataKeyPath)
	}
	if bootstrapResult.MigratedLegacy {
		log.Printf("CPAMP legacy data migrated")
	}

	manager := collector.NewManager(cfg, db)
	collectorService := collectorservice.New(manager)
	collectorWorker := worker.NewCollectorWorker(cfg, db, collectorService)
	walMaintenance, err := sqliterepo.NewWALMaintenance(cfg.DBPath)
	if err != nil {
		log.Printf("configure SQLite WAL maintenance: %v", err)
	}

	serverApp := httpapi.New(cfg, db, manager)
	derivedMaintenance := attachDerivedMaintenance(ctx, serverApp.AppContext(), cfg.DBPath)
	defer derivedMaintenance.Close()
	if serverApp.AppContext() != nil && serverApp.AppContext().UpdateCheckService != nil {
		updateSvc := serverApp.AppContext().UpdateCheckService
		updateSvc.WithPostFreezeInitHook(
			func(hookCtx context.Context) error {
				if err := sqliterepo.Migrate(db.SQLDB()); err != nil {
					return err
				}
				if _, err := bootstrapservice.Run(hookCtx, cfg, db, dataKeyCreated); err != nil {
					return err
				}
				return nil
			},
			func(afterCtx context.Context) {
				if err := db.RunDerivedStartupMaintenance(afterCtx); err != nil && afterCtx.Err() == nil {
					log.Printf("[startup] post-freeze index preparation failed: %v", err)
				}
			},
		)
		middleware.SetProcessTrialHoldReleaseHook(func() {
			updateSvc.RecoverPendingActivation(ctx)
		})
		updateSvc.RecoverPendingActivation(ctx)
	}
	if walMaintenance != nil {
		walMaintenance.Start(ctx)
		defer func() {
			if err := walMaintenance.Close(); err != nil {
				log.Printf("close SQLite WAL maintenance: %v", err)
			}
		}()
	}
	serverApp.AppContext().DatabaseMaintenance = walMaintenance
	recoveryCtx, cancelRecovery := context.WithTimeout(context.Background(), 10*time.Second)
	if err := serverApp.AppContext().CodexInspectionService.Recover(recoveryCtx); err != nil && !errors.Is(err, codexinspectionservice.ErrTrialHoldActive) {
		log.Printf("recover codex inspection runs: %v", err)
	}
	cancelRecovery()
	automationSettingsService := serverApp.AppContext().AccountProcessingPolicyService
	runtimeSettings := automationSettingsService.RuntimeSettings(ctx)
	rateLimitAutoDisableWorker := worker.NewRateLimitAutoDisableWorkerWithMutationCoordinator(
		db,
		serverApp.AppContext().AuthFileMutationCoordinator,
		collector.RuntimeConfig{
			CPAUpstreamURL: cfg.CPAUpstreamURL,
			ManagementKey:  cfg.ManagementKey,
		},
	)
	serverApp.AppContext().QuotaCooldownRecoveryService = rateLimitAutoDisableWorker
	accountActionWorker := worker.NewAccountActionCandidateWorkerWithMutationCoordinator(
		db,
		serverApp.AppContext().AuthFileMutationCoordinator,
		runtimeSettings.AccountActionsAutoDisable,
	)
	accountHistoryRollupWorker := worker.NewAccountHistoryRollupWorker(db)
	accountHistoryRollupWorker.SetInitialDelay(0)
	accountHistoryRollupWorker.SetWritePressureFunc(manager.WritePressureActive)
	usageDerivedRollupWorker := worker.NewUsagePricingRollupWorker(db)
	usageDerivedRollupWorker.SetInitialDelay(3 * time.Second)
	usageDerivedRollupWorker.SetWritePressureFunc(manager.WritePressureActive)
	usageAnalyticsCubeWorker := worker.NewUsageAnalyticsCubeWorker(db)
	usageAnalyticsCubeWorker.SetInitialDelay(10 * time.Second)
	usageAnalyticsCubeWorker.SetWritePressureFunc(manager.WritePressureActive)
	serverApp.AppContext().ModelPriceService.SetPricesChangedNotifier(func() {
		usageDerivedRollupWorker.Wake()
		usageAnalyticsCubeWorker.Wake()
	})
	var usageHourlyAggregateWorker *worker.UsageHourlyAggregateWorker
	if cfg.DashboardHourlyRollupEnabled {
		usageHourlyAggregateWorker = worker.NewUsageHourlyAggregateWorker(db)
		usageHourlyAggregateWorker.SetInitialDelay(6 * time.Second)
		usageHourlyAggregateWorker.SetWritePressureFunc(manager.WritePressureActive)
	}
	identityProjectionWorker := identityprojectionapp.NewWorker(db.IdentityProjections)
	identityProjectionWorker.SetPeriodicPhaseOffset(9 * time.Second)
	usageArchiveRetentionWorker := newUsageArchiveRetentionWorker(cfg, serverApp)

	wakeRollupWorkers := func() {
		accountHistoryRollupWorker.Wake()
		usageDerivedRollupWorker.Wake()
		if usageHourlyAggregateWorker != nil {
			usageHourlyAggregateWorker.Wake()
		}
		usageAnalyticsCubeWorker.Wake()
		identityProjectionWorker.Wake()
	}
	serverApp.AppContext().UsageService.SetEventsInsertedNotifier(wakeRollupWorkers)
	automationRuntime := worker.NewAutomationRuntime(
		automationSettingsService,
		rateLimitAutoDisableWorker,
		accountActionWorker,
	)
	serverApp.AppContext().AutomationRuntimeService = automationRuntime
	manager.SetUsageEventHandler(worker.NewUsageEventFanout(
		automationRuntime.UsageEventHandler(),
		accountHistoryRollupWorker,
		usageDerivedRollupWorker,
		usageHourlyAggregateWorker,
		usageAnalyticsCubeWorker,
		collector.UsageEventHandlerFunc(func(ctx context.Context, _ collector.RuntimeConfig, events []usage.Event) {
			identityProjectionWorker.HandleUsageEvents(ctx, events)
		}),
	))

	pprofServer, err := newPprofServer(cfg.PprofAddr)
	if err != nil {
		log.Fatalf("configure pprof: %v", err)
	}
	var bgWG sync.WaitGroup
	if pprofServer != nil {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			log.Printf("cpamp pprof listening on %s", pprofServer.Addr)
			if err := pprofServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("pprof server: %v", err)
			}
		}()
	}

	codexInspectionWorker := worker.NewCodexInspectionWorker(serverApp.AppContext().Store, serverApp.AppContext().CodexInspectionService)
	codexInspectionWorker.SetInitialDelay(12 * time.Second)
	runtimeWiring, err := wireLegacyOrUpgradeRuntime(ctx, cfg, db, serverApp, manager, collectorWorker, protector, startupHandler, identityProjectionWorker.Wake)
	defer runtimeWiring.close()
	defer func() {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelStop()
		_ = manager.StopAndWait(stopCtx)
	}()
	upgradeCanonical := runtimeWiring.canonical
	if err != nil {
		if ctx.Err() != nil {
			shutdownHTTPServer(server, freshHTTPShutdownTimeout)
			if pprofServer != nil {
				pprofCtx, cancelPprof := context.WithTimeout(context.Background(), 5*time.Second)
				if err := pprofServer.Shutdown(pprofCtx); err != nil {
					log.Printf("shutdown pprof: %v", err)
					_ = pprofServer.Close()
				}
				cancelPprof()
			}
			bgWG.Wait()
			upgradeCanonical.Wait()
			return
		}
		failStartup("wire runtime: %v", err)
	}
	runtimeWiring.startWorkers(ctx, &bgWG)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		serverApp.AppContext().UpdateCheckService.Run(ctx)
	}()
	if err := serverApp.AppContext().UsageService.StartImportSessionCleanup(ctx); err != nil {
		log.Printf("[startup] start usage import session cleanup: %v", err)
	}

	if !middleware.IsProcessTrialHoldActive() {
		if err := db.RunDerivedStartupMaintenance(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[startup] post-listen index preparation failed; continuing without blocking background workers: %v", err)
		}
	}
	if ctx.Err() == nil {
		log.Printf("[startup] starting background workers")
		automationRuntime.Start(ctx)
		codexInspectionWorker.Start(ctx)
		worker.NewClaudeQuotaWorker(serverApp.AppContext().ManagerConfigService, serverApp.AppContext().QuotaSnapshotService).Start(ctx, serverApp.AppContext().Store)
		worker.NewCodexTierPriorityWorker(serverApp.AppContext().ManagerConfigService).Start(ctx)
		worker.NewModelPriceFillWorker(
			usagemetrics.New(db, cfg.DashboardHourlyRollupEnabled),
			serverApp.AppContext().ModelPriceService,
		).Start(ctx)
		accountHistoryRollupWorker.Start(ctx)
		usageDerivedRollupWorker.Start(ctx)
		if usageHourlyAggregateWorker != nil {
			usageHourlyAggregateWorker.Start(ctx)
		}
		usageAnalyticsCubeWorker.Start(ctx)
		identityProjectionWorker.Start(ctx)
		db.SetDerivedMaintenanceInitialDelay(18 * time.Second)
		db.SetDerivedMaintenanceWritePressureFunc(manager.WritePressureActive)
		db.StartDerivedMaintenance(ctx)
		collectorWorker.Start(ctx)
		legacyQuotaSnapshotMigrationWorker := worker.NewLegacyQuotaSnapshotMigrationWorker(db)
		legacyQuotaSnapshotMigrationWorker.Start(ctx)

		var retentionStartMu sync.Mutex
		retentionStopped := false
		usageCacheAccountingMigrationWorker := worker.NewUsageCacheAccountingMigrationWorker(db, func() {
			retentionStartMu.Lock()
			stopped := retentionStopped || ctx.Err() != nil
			if !stopped {
				bgWG.Add(1)
				go func() {
					defer bgWG.Done()
					if err := waitForUsageResponseMetadataBackfill(ctx, db); err != nil {
						if ctx.Err() == nil {
							log.Printf("usage response metadata backfill: %v", err)
						}
						return
					}
					retentionStartMu.Lock()
					canStart := !retentionStopped && ctx.Err() == nil
					if canStart && usageArchiveRetentionWorker != nil {
						usageArchiveRetentionWorker.Start(ctx)
					}
					retentionStartMu.Unlock()
				}()
			}
			retentionStartMu.Unlock()
		})
		usageCacheAccountingMigrationWorker.SetDerivedInvalidatedCallback(wakeRollupWorkers)
		historicalBackfillOpts := worker.UpgradeHistoricalBackfillOptions{
			ForbiddenTargetDir: filepath.Dir(cfg.DBPath),
			WakeRollups:        wakeRollupWorkers,
			OnCompleted: func() {
				retentionStartMu.Lock()
				stopped := retentionStopped || ctx.Err() != nil
				if !stopped {
					if err := serverApp.AppContext().UsageService.StartArchiveJobs(ctx); err != nil {
						log.Printf("[startup] start usage archive jobs: %v", err)
					}
					usageCacheAccountingMigrationWorker.Start(ctx)
				}
				retentionStartMu.Unlock()
			},
		}
		if cfg.BackfillReaderSocket != "" {
			socketPath := cfg.BackfillReaderSocket
			historicalBackfillOpts.SourceFactory = func(string) worker.HistoricalBackfillSource {
				return worker.NewSocketReadOnlyBackfillSource(socketPath)
			}
		}
		upgradeHistoricalBackfillWorker := worker.NewUpgradeHistoricalBackfillWorker(db, historicalBackfillOpts)
		upgradeHistoricalBackfillWorker.Start(ctx)
		derivedMaintenance.StartupReady()

		shutdownLegacyRuntime(
			ctx,
			stop,
			serverResult,
			startupHandler,
			codexInspectionWorker,
			collectorWorker,
			pprofServer,
			server,
			usageArchiveRetentionWorker,
			serverApp.AppContext().UsageService,
			legacyRuntimeShutdownHooks{
				collectorManager: manager,
				importSessions:   serverApp.AppContext().UsageService,
				stopAsyncActivation: func(stopCtx context.Context) error {
					if serverApp.AppContext() == nil || serverApp.AppContext().UpdateCheckService == nil {
						return nil
					}
					return serverApp.AppContext().UpdateCheckService.StopAndWait(stopCtx)
				},
				stopRetentionStart: func() {
					retentionStartMu.Lock()
					retentionStopped = true
					retentionStartMu.Unlock()
				},
				waitHistoricalBackfill: upgradeHistoricalBackfillWorker.Wait,
				waitMigration:          usageCacheAccountingMigrationWorker.Wait,
				waitBackground:         bgWG.Wait,
				waitUpgradeCanonical:   upgradeCanonical.Wait,
				workerWaits: []func(){
					automationRuntime.Wait,
					accountHistoryRollupWorker.Wait,
					usageDerivedRollupWorker.Wait,
					usageAnalyticsCubeWorker.Wait,
					usageHourlyAggregateWorker.Wait,
					legacyQuotaSnapshotMigrationWorker.Wait,
					identityProjectionWorker.Wait,
					db.WaitDerivedMaintenance,
				},
			},
		)
		return
	}

	shutdownLegacyRuntime(
		ctx,
		stop,
		serverResult,
		startupHandler,
		codexInspectionWorker,
		collectorWorker,
		pprofServer,
		server,
		usageArchiveRetentionWorker,
		serverApp.AppContext().UsageService,
		legacyRuntimeShutdownHooks{
			collectorManager: manager,
			importSessions:   serverApp.AppContext().UsageService,
			stopAsyncActivation: func(stopCtx context.Context) error {
				if serverApp.AppContext() == nil || serverApp.AppContext().UpdateCheckService == nil {
					return nil
				}
				return serverApp.AppContext().UpdateCheckService.StopAndWait(stopCtx)
			},
			waitBackground:       bgWG.Wait,
			waitUpgradeCanonical: upgradeCanonical.Wait,
			workerWaits: []func(){
				identityProjectionWorker.Wait,
				db.WaitDerivedMaintenance,
			},
		},
	)
}

type legacyOrUpgradeRuntimeWiring struct {
	canonical         *upgradeCanonicalServer
	historyWorker     *worker.CredentialLineageAutoLinkWorker
	runtimeReconciler *runtimeservice.Reconciler
	identityWorker    *identityreconcile.Worker
	closeUpgradeKeys  func()
}

// wireLegacyOrUpgradeRuntime assembles the runtime-dependent graph and makes
// it visible only once authority, mutation policy and trial readiness agree.
// Workers start separately, after the initial Ingress publication attempt.
func wireLegacyOrUpgradeRuntime(
	ctx context.Context,
	cfg config.Config,
	db *store.Store,
	serverApp *httpapi.Server,
	manager *collector.Manager,
	collectorWorker *worker.CollectorWorker,
	protector *security.Protector,
	startup *startupHTTPHandler,
	wakeProjection func(),
) (*legacyOrUpgradeRuntimeWiring, error) {
	wiring := &legacyOrUpgradeRuntimeWiring{}
	authority := loadCompletedUpgradeRouting(ctx, upgradeoperation.New(db.SQLDB()))
	dep := upgradeCanonicalDependencies{authority: &authority}
	if authority.err != nil {
		return wiring, attachCompletedUpgradeRouting(ctx, cfg, db, serverApp, nil, dep)
	}
	legacy := authority.op.Stage == ""
	if cfg.IsLinuxUserExternal() && !legacy && authority.evidence.TargetMode == model.UpgradeTargetManaged {
		return wiring, fmt.Errorf("refusing to open Managed upgraded installation under %s deployment profile", config.DeploymentProfileLinuxUserExternal)
	}
	embedded := cfg.EmbeddedRuntimeConfigured() && (legacy || authority.evidence.TargetMode == model.UpgradeTargetManaged)
	appCtx := serverApp.AppContext()
	var runtimeClient runtimeservice.RuntimeClient
	var artifactClient *runtimeservice.ArtifactClient
	if embedded {
		tokenSource := runtimeservice.NewFileRuntimeTokenSource(cfg.RuntimeTokenFile)
		runtimeClient = runtimeservice.NewEmbeddedClientWithTokenSource(cfg.RuntimeURL, tokenSource)
		artifactClient = runtimeservice.NewArtifactClientWithTokenSource(cfg.RuntimeURL, tokenSource)
		identityWorker, err := wireEmbeddedIdentity(serverApp, db, runtimeClient)
		if err != nil {
			return wiring, err
		}
		wiring.identityWorker = identityWorker
	} else if legacy {
		runtimeClient = runtimeservice.NewExternalClientWithConnectionSource(
			func(statusCtx context.Context) (string, string, error) {
				externalConfig, _, _, err := appCtx.ManagerConfigService.ResolveManagerConfigWithSource(statusCtx)
				if err != nil {
					return "", "", err
				}
				return externalConfig.CPAConnection.CPABaseURL, externalConfig.CPAConnection.ManagementKey, nil
			},
		)
	}
	if legacy {
		mode := model.RuntimeModeExternal
		if embedded {
			mode = model.RuntimeModeEmbedded
		}
		appCtx.CPAUpdateService = cpaupdateservice.New(db, runtimeClient, mode).
			WithArtifactClient(artifactClient).
			WithProductCompleteProbe(newServerProductCompleteProbe(serverApp))
	}
	upgradeUsageSvc := usageapp.New(identityusagerepo.New(db.SQLDB()), func() usageapp.CollectionPhase { return collectionPhaseFor(manager.Status().Collector) })
	upgradeKeysHandler, closeUpgradeKeys, err := newUpgradeAPIKeysHandler(upgradeAPIKeysConfig{
		DB: db.SQLDB(), Protector: protector, Runtime: runtimeClient,
		SupervisorRoots: cfg.TrustedSupervisorRoots(),
		Usage:           upgradeUsageSvc,
		WakeProjection:  wakeProjection,
	})
	if err != nil {
		return wiring, fmt.Errorf("initialize upgraded key workspace: %w", err)
	}
	wiring.closeUpgradeKeys = closeUpgradeKeys
	attachUpgradeUsageStartupObserver(manager, upgradeUsageStartupConfig{
		DB:                   db.SQLDB(),
		Store:                db,
		Protector:            protector,
		Runtime:              runtimeClient,
		ManagerConfigService: appCtx.ManagerConfigService,
		Usage:                upgradeUsageSvc,
		Rejection:            upgradeKeysHandler.rejection,
		CollectorWorker:      collectorWorker,
	})
	serverApp.SetUpgradeAPIKeys(upgradeKeysHandler.serveHTTP)
	trialReadiness := func(canonical *upgradeCanonicalServer, desiredStore runtimeservice.DesiredStateStore) middleware.TrialReadinessFunc {
		if embedded {
			// The upgrade desired store already holds the lifecycle lock during
			// reconciliation. Use the raw client, not the lock-taking adapter.
			wiring.runtimeReconciler = runtimeservice.NewReconciler(runtimeClient, desiredStore, runtimeservice.DefaultReconcileInterval, log.Printf)
		}
		return legacyOrUpgradeTrialReadiness(cfg, canonical, desiredStore, runtimeClient, wiring.runtimeReconciler)
	}
	if legacy {
		// No Completed upgrade authority is published for a legacy store.
		startup.SetTrialReadiness(trialReadiness(nil, db))
		startup.SetReady(serverApp.Handler())
		return wiring, nil
	}
	// Publish the rescan callback before exposing the HTTP handler. The
	// completed routing authority is rechecked on every worker step.
	if authority.evidence.TargetMode == model.UpgradeTargetManaged {
		appCtx := serverApp.AppContext()
		wiring.historyWorker = worker.NewCredentialLineageAutoLinkWorker(appCtx.CredentialLineageService, worker.CredentialLineageAutoLinkOptions{
			Eligible:        func(ctx context.Context) (bool, error) { return wiring.canonical.embeddedMutationsEnabled(ctx) },
			ArchiveActive:   appCtx.UsageService.ArchiveConflictsWithDatabaseMaintenance,
			BackfillPending: func(c context.Context) (bool, error) { return sqliterepo.HistoricalBackfillPending(c, db.SQLDB()) },
		})
		appCtx.CredentialHistoryWake = wiring.historyWorker.Wake
	}
	dep.Protector = protector
	dep.Workspace = upgradeKeysHandler
	dep.Runtime = runtimeClient
	dep.Artifact = artifactClient
	dep.CollectorWorker = collectorWorker
	dep.Startup = startup
	dep.CanonicalOut = &wiring.canonical
	dep.trialReadiness = trialReadiness
	return wiring, attachCompletedUpgradeRouting(ctx, cfg, db, serverApp, upgradeKeysHandler.gatewayAdmitted, dep)
}

func (w *legacyOrUpgradeRuntimeWiring) close() {
	if w == nil {
		return
	}
	w.historyWorker.Wait()
	if w.closeUpgradeKeys != nil {
		w.closeUpgradeKeys()
	}
}

func (w *legacyOrUpgradeRuntimeWiring) startWorkers(ctx context.Context, wg *sync.WaitGroup) {
	if w == nil {
		return
	}
	w.historyWorker.Start(ctx)
	if w.runtimeReconciler != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.runtimeReconciler.Run(ctx)
		}()
	}
	if w.identityWorker != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.identityWorker.Run(ctx)
		}()
	}
}

func wireEmbeddedIdentity(serverApp *httpapi.Server, db *store.Store, runtimeClient runtimeservice.RuntimeClient) (*identityreconcile.Worker, error) {
	instanceID, err := identity.NewAPIKeyID()
	if err != nil {
		return nil, fmt.Errorf("create identity process instance: %w", err)
	}
	identityClock := identitymutation.NewMonotonicMillis(nil)
	mutationRepo, ok := db.Identities.(identitystoreports.MutationRepository)
	if !ok {
		return nil, errors.New("identity store does not support API-key mutation intents")
	}
	mutationSvc, err := identitymutation.NewService(identitymutation.Config{
		RuntimeObserver:   runtimeClient,
		InventoryClient:   cpaidentityinventory.New(nil, nil),
		Repository:        mutationRepo,
		ProcessInstanceID: string(instanceID),
		TimeSource:        identityClock,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize API-key mutation service: %w", err)
	}
	credentialRepo, ok := db.Identities.(identitystoreports.CredentialDeleteRepository)
	if !ok {
		return nil, errors.New("identity store does not support credential delete intents")
	}
	credentialDeleteSvc, err := credentialdeletemutation.NewService(credentialdeletemutation.Config{
		RuntimeObserver:   runtimeClient,
		Repository:        credentialRepo,
		ProcessInstanceID: string(instanceID),
		TimeSource:        identityClock,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize credential delete service: %w", err)
	}
	appCtx := serverApp.AppContext()
	identityReconcileSvc, err := identityreconcile.NewService(identityreconcile.Config{
		RuntimeObserver: runtimeClient,
		ConnectionResolver: func(connCtx context.Context) (string, string, error) {
			setup, ok, err := appCtx.ManagerConfigService.ResolveSetup(connCtx)
			if err != nil {
				return "", "", err
			}
			if !ok {
				return "", "", errors.New("CPA connection setup is not available")
			}
			return setup.CPAUpstreamURL, setup.ManagementKey, nil
		},
		InventoryClient:   cpaidentityinventory.New(nil, nil),
		IdentityRepo:      db.Identities,
		ProcessInstanceID: string(instanceID),
		TimeSource:        identityClock,
		BeforeCapture: func(captureCtx context.Context) error {
			return retryIdentityForwardCompletions(captureCtx,
				mutationSvc.RetryForwardCompletions, credentialDeleteSvc.RetryForwardCompletions)
		},
		CredentialDeletePhysicalObserver: func(captureCtx context.Context, baseURL, managementKey, runtimeIdentity string) (map[string]identitystoreports.PhysicalSourceEvidence, error) {
			pending, err := credentialDeleteSvc.PendingPhysicalSources(captureCtx, runtimeIdentity)
			if err != nil {
				return nil, err
			}
			evidence := make(map[string]identitystoreports.PhysicalSourceEvidence, len(pending))
			client := cpaauthfiles.New(nil)
			for _, item := range pending {
				present, probeErr := client.PhysicalFileExists(captureCtx, baseURL, managementKey, item.PhysicalName)
				if probeErr != nil {
					continue
				}
				if present {
					evidence[item.IntentID] = identitystoreports.PhysicalSourcePresent
				} else {
					evidence[item.IntentID] = identitystoreports.PhysicalSourceAbsent
				}
			}
			return evidence, nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("initialize identity reconcile service: %w", err)
	}
	appCtx.ProxyService.SetAPIKeyMutationService(mutationSvc)
	appCtx.ProxyService.SetCredentialDeleteService(credentialDeleteSvc)
	identityWorker := identityreconcile.NewWorker(identityReconcileSvc, log.Printf)
	identityWorker.SetPeriodicPhaseOffset(15 * time.Second)
	return identityWorker, nil
}

func newUsageArchiveRetentionWorker(cfg config.Config, serverApp *httpapi.Server) *worker.UsageArchiveRetentionWorker {
	if !cfg.DashboardHourlyRollupEnabled || serverApp == nil || serverApp.AppContext() == nil || serverApp.AppContext().UsageService == nil {
		return nil
	}
	initialDays := 0
	if cfg.UsageArchiveRetentionEnabled && cfg.UsageArchiveRetentionDays > 0 {
		initialDays = cfg.UsageArchiveRetentionDays
	}
	retentionWorker := worker.NewUsageArchiveRetentionWorker(
		serverApp.AppContext().UsageService,
		initialDays,
	)
	if serverApp.AppContext().ManagerConfigService != nil {
		retentionWorker.SetSettingsResolver(serverApp.AppContext().ManagerConfigService.ResolveRetention)
		serverApp.AppContext().ManagerConfigService.SetRetentionChangedNotifier(retentionWorker.Wake)
	}
	return retentionWorker
}

type legacyRuntimeShutdownHooks struct {
	collectorManager       interface{ StopAndWait(context.Context) error }
	importSessions         interface{ StopAndWaitImportSessions(context.Context) error }
	stopAsyncActivation    func(context.Context) error
	stopRetentionStart     func()
	waitHistoricalBackfill func()
	waitMigration          func()
	waitBackground         func()
	waitUpgradeCanonical   func()
	workerWaits            []func()
	httpShutdownTimeout    time.Duration
	drainTimeout           time.Duration
}

func shutdownLegacyRuntime(
	ctx context.Context,
	stop context.CancelFunc,
	serverResult <-chan error,
	startupHandler *startupHTTPHandler,
	codexInspectionWorker codexInspectionStopper,
	collectorWorker interface{ Stop(context.Context) },
	pprofServer *http.Server,
	server *http.Server,
	usageArchiveRetentionWorker codexInspectionStopper,
	usageArchiveJobs interface{ WaitArchiveJobs(context.Context) error },
	extra ...legacyRuntimeShutdownHooks,
) {
	var hooks legacyRuntimeShutdownHooks
	if len(extra) > 0 {
		hooks = extra[0]
	}
	select {
	case <-ctx.Done():
		select {
		case err := <-serverResult:
			if err != nil {
				log.Printf("http server stopped unexpectedly: %v", err)
			}
		default:
		}
	case err := <-serverResult:
		if err != nil {
			log.Printf("http server stopped unexpectedly: %v", err)
		}
		// Ensure every worker using the shared process context observes the same
		// shutdown even when the HTTP listener, rather than a signal, initiated it.
		if stop != nil {
			stop()
		}
	}
	if hooks.stopRetentionStart != nil {
		hooks.stopRetentionStart()
	}
	if startupHandler != nil {
		startupHandler.BeginShutdown()
	}
	httpShutdownTimeout := hooks.httpShutdownTimeout
	if httpShutdownTimeout <= 0 {
		httpShutdownTimeout = 10 * time.Second
	}
	if server != nil {
		httpCtx, cancelHTTP := context.WithTimeout(context.Background(), httpShutdownTimeout)
		if err := server.Shutdown(httpCtx); err != nil {
			log.Printf("shutdown: %v", err)
			_ = server.Close()
		}
		cancelHTTP()
	}
	if pprofServer != nil {
		pprofCtx, cancelPprof := context.WithTimeout(context.Background(), httpShutdownTimeout)
		if err := pprofServer.Shutdown(pprofCtx); err != nil {
			log.Printf("shutdown pprof: %v", err)
			_ = pprofServer.Close()
		}
		cancelPprof()
	}
	if hooks.stopAsyncActivation != nil {
		asyncStopCtx, cancelAsyncStop := context.WithTimeout(context.Background(), 10*time.Second)
		if err := hooks.stopAsyncActivation(asyncStopCtx); err != nil {
			log.Printf("shutdown async slot activation: %v", err)
		}
		cancelAsyncStop()
	}
	stopCodexInspectionWorker(codexInspectionWorker, 20*time.Second)
	collectorCtx, cancelCollector := context.WithTimeout(context.Background(), 10*time.Second)
	if collectorWorker != nil {
		collectorWorker.Stop(collectorCtx)
	}
	if hooks.collectorManager != nil {
		if err := hooks.collectorManager.StopAndWait(collectorCtx); err != nil {
			log.Printf("shutdown collector manager: %v", err)
		}
	}
	cancelCollector()
	if hooks.waitHistoricalBackfill != nil {
		hooks.waitHistoricalBackfill()
	}
	if hooks.waitMigration != nil {
		hooks.waitMigration()
	}
	if hooks.waitBackground != nil {
		hooks.waitBackground()
	}
	if hooks.waitUpgradeCanonical != nil {
		hooks.waitUpgradeCanonical()
	}
	drainTimeout := hooks.drainTimeout
	if drainTimeout <= 0 {
		drainTimeout = 10 * time.Second
	}
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), drainTimeout)
	defer cancelDrain()
	if usageArchiveRetentionWorker != nil {
		if err := usageArchiveRetentionWorker.StopAndWait(drainCtx); err != nil {
			log.Printf("shutdown usage archive retention: %v", err)
		}
	}
	if hooks.importSessions != nil {
		if err := hooks.importSessions.StopAndWaitImportSessions(drainCtx); err != nil {
			log.Printf("shutdown usage import sessions: %v", err)
		}
	}
	if usageArchiveJobs != nil {
		if err := usageArchiveJobs.WaitArchiveJobs(drainCtx); err != nil {
			log.Printf("shutdown usage archive jobs: %v", err)
		}
	}
	for _, waitFn := range hooks.workerWaits {
		if waitFn != nil {
			waitFn()
		}
	}
}

func retryIdentityForwardCompletions(ctx context.Context, apiKeyRetry, credentialRetry func(context.Context) error) error {
	apiKeyErr := apiKeyRetry(ctx)
	credentialErr := credentialRetry(ctx)
	return errors.Join(apiKeyErr, credentialErr)
}

func serveHTTPServer(server *http.Server, listener net.Listener, stop context.CancelFunc, result chan<- error) {
	err := server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	result <- err
	stop()
}

const freshHTTPShutdownTimeout = freshRuntimeMutationBudget + 5*time.Second

func shutdownHTTPServer(server *http.Server, timeout time.Duration) {
	if server == nil {
		return
	}
	if sh, ok := server.Handler.(interface{ BeginShutdown() }); ok {
		sh.BeginShutdown()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("HTTP server shutdown timed out after %s; waiting for active database owners before closing store: %v", timeout, err)
	}
}

// awaitReadOnlyShutdownSignal waits until ctx cancels or server.Serve reports exit.
func awaitReadOnlyShutdownSignal(ctx context.Context, result <-chan error) {
	var done <-chan struct{}
	if ctx != nil {
		done = ctx.Done()
	}
	select {
	case <-done:
	case err := <-result:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("read-only discovery server stopped: %v", err)
		}
	}
}

// waitForReadOnlyStartup serves a Fresh or read-only discovery listener until
// ctx cancels or server.Serve exits, then drains active HTTP handlers within
// freshHTTPShutdownTimeout before callers close the admitted store.
func waitForReadOnlyStartup(ctx context.Context, server *http.Server, result <-chan error) {
	awaitReadOnlyShutdownSignal(ctx, result)
	shutdownHTTPServer(server, freshHTTPShutdownTimeout)
}

type codexInspectionStopper interface {
	StopAndWait(context.Context) error
}

func stopCodexInspectionWorker(stopper codexInspectionStopper, timeout time.Duration) {
	if stopper == nil {
		return
	}
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), timeout)
	err := stopper.StopAndWait(shutdownCtx)
	cancelShutdown()
	if err == nil {
		return
	}
	// Shutdown must remain bounded. The worker has already fenced new starts and
	// cancelled owned work; if it still cannot finish within the grace period,
	// leave an explicit error for the supervisor and let startup recovery reclaim
	// the expired lease instead of hanging the process indefinitely.
	log.Printf("shutdown codex inspection worker: %v; continuing bounded process shutdown", err)
}

func newPprofServer(addr string) (*http.Server, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil, nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid address %q: %w", addr, err)
	}
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("pprof address must use a loopback host: %q", addr)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", httppprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", httppprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", httppprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", httppprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", httppprof.Trace)
	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}, nil
}

const usageResponseMetadataBackfillRetryDelay = 5 * time.Second

func waitForUsageResponseMetadataBackfill(ctx context.Context, db *store.Store) error {
	return waitForBackfillReadiness(ctx, usageResponseMetadataBackfillRetryDelay, func(runCtx context.Context) error {
		return runUsageResponseMetadataBackfill(runCtx, db)
	})
}

func waitForBackfillReadiness(ctx context.Context, retryDelay time.Duration, run func(context.Context) error) error {
	if run == nil {
		return errors.New("usage response metadata backfill is not configured")
	}
	if retryDelay <= 0 {
		retryDelay = time.Second
	}
	for {
		err := run(ctx)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("usage response metadata backfill failed; will retry: %v", err)
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func runUsageResponseMetadataBackfill(ctx context.Context, db *store.Store) error {
	const batchLimit = 1000
	total := 0
	for {
		done, blocked := middleware.BeginBackgroundMutation()
		if blocked {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		updated, err := db.BackfillUsageResponseMetadata(ctx, batchLimit)
		done()
		if err != nil {
			return err
		}
		if updated == 0 {
			if total > 0 {
				log.Printf("usage response metadata backfill completed: updated=%d", total)
			}
			return nil
		}
		total += updated
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func newServerProductCompleteProbe(serverApp *httpapi.Server) func(context.Context) (bool, error) {
	return func(probeCtx context.Context) (bool, error) {
		if serverApp == nil || serverApp.AppContext() == nil || serverApp.AppContext().SetupService == nil {
			return false, errors.New("setup service unavailable")
		}
		info, err := serverApp.AppContext().SetupService.Info(probeCtx)
		if err != nil {
			return false, err
		}
		return info.AdminReady && info.ProjectInitialized && !info.SetupRequired, nil
	}
}
func legacyOrUpgradeTrialReadiness(
	cfg config.Config,
	upgradeCanonical *upgradeCanonicalServer,
	desiredStore runtimeservice.DesiredStateStore,
	runtimeClient runtimeservice.RuntimeClient,
	reconciler *runtimeservice.Reconciler,
) middleware.TrialReadinessFunc {
	return func(ctx context.Context) (middleware.TrialReadinessStatus, bool) {
		if (upgradeCanonical == nil && !cfg.EmbeddedRuntimeConfigured()) ||
			(upgradeCanonical != nil && upgradeCanonical.targetMode == model.UpgradeTargetExternal) {
			return middleware.TrialReadinessStatus{
				Required: false,
				Ready:    true,
				Failed:   false,
				Reason:   "external_mode",
			}, true
		}
		if desiredStore == nil {
			return middleware.TrialReadinessStatus{
				Required: false,
				Ready:    true,
				Failed:   false,
				Reason:   "setup_incomplete",
			}, true
		}
		desired, found, err := desiredStore.LoadEmbeddedRuntimeDesiredState(ctx)
		if err != nil {
			return middleware.TrialReadinessStatus{
				Required: true,
				Ready:    false,
				Failed:   false,
				Reason:   "runtime_starting",
			}, true
		}
		if !found {
			return middleware.TrialReadinessStatus{
				Required: false,
				Ready:    true,
				Failed:   false,
				Reason:   "setup_incomplete",
			}, true
		}
		if desired.DesiredLifecycle == model.EmbeddedRuntimeDesiredStopped {
			return middleware.TrialReadinessStatus{
				Required: false,
				Ready:    true,
				Failed:   false,
				Reason:   "desired_stopped",
			}, true
		}
		return evaluateEmbeddedTrialReadiness(ctx, runtimeClient, reconciler, desired.Revision), true
	}
}
