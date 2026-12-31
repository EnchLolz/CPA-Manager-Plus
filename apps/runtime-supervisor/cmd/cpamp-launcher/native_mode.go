//go:build unix

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func checkNativeUpgradeSwapLock(homeDir string) error {
	lockDir := filepath.Join(homeDir, ".upgrade.lock")
	swappingFile := filepath.Join(lockDir, "swapping")
	lockSt, err := os.Lstat(lockDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("refusing to launch while upgrade swap lock cannot be inspected: %w", err)
	}
	if lockSt.Mode()&fs.ModeSymlink != 0 || !lockSt.IsDir() {
		return fmt.Errorf("refusing to launch while upgrade lock path %s is not a regular directory", lockDir)
	}
	swapSt, err := os.Lstat(swappingFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("refusing to launch while upgrade swap lock cannot be inspected: %w", err)
	}
	if swapSt.Mode()&fs.ModeSymlink != 0 || !swapSt.Mode().IsRegular() {
		return fmt.Errorf("refusing to launch while an upgrade directory swap is active (%s)", swappingFile)
	}
	pidFile := filepath.Join(lockDir, "pid")
	pidSt, err := os.Lstat(pidFile)
	if err != nil || pidSt.Mode()&fs.ModeSymlink != 0 || !pidSt.Mode().IsRegular() {
		return fmt.Errorf("refusing to launch while an upgrade directory swap is active (%s)", swappingFile)
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		return fmt.Errorf("refusing to launch while an upgrade directory swap is active (%s)", swappingFile)
	}
	pidText := strings.TrimSpace(strings.SplitN(string(rawPID), "\n", 2)[0])
	pid, convErr := strconv.Atoi(pidText)
	if convErr != nil || pid <= 0 || !isDecimalDigits(pidText) {
		return fmt.Errorf("refusing to launch while an upgrade directory swap is active (%s)", swappingFile)
	}
	killErr := unix.Kill(pid, 0)
	if killErr == nil || errors.Is(killErr, unix.EPERM) {
		return fmt.Errorf("refusing to launch while an upgrade directory swap is active (pid %d)", pid)
	}
	var artifacts []string
	if entries, readErr := os.ReadDir(homeDir); readErr == nil {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".upgrade-backup.") || strings.HasPrefix(name, ".upgrade-stage.") {
				artifacts = append(artifacts, filepath.Join(homeDir, name))
			}
		}
	}
	artifactNote := ""
	if len(artifacts) > 0 {
		artifactNote = fmt.Sprintf("; leftover artifacts: %s", strings.Join(artifacts, ", "))
	}
	if errors.Is(killErr, unix.ESRCH) {
		return fmt.Errorf(
			"refusing to launch: %s remains from an interrupted or failed-rollback upgrade swap (exited pid %d%s); verify installation integrity, restore from backup if needed, and inspect slot-state.json before manually removing %s or re-running a clean upgrade",
			swappingFile,
			pid,
			artifactNote,
			lockDir,
		)
	}
	return fmt.Errorf(
		"refusing to launch: %s exists and upgrade swap process state for pid %d could not be verified (%v%s); verify installation integrity, restore from backup if needed, and inspect slot-state.json before manually removing %s or re-running a clean upgrade",
		swappingFile,
		pid,
		killErr,
		artifactNote,
		lockDir,
	)
}

func resolveNativeCPAIdentity(envMap map[string]string, allowNonRoot bool) (int, int, error) {
	uidRaw := strings.TrimSpace(envMap["CPAMP_RUNTIME_CPA_UID"])
	gidRaw := strings.TrimSpace(envMap["CPAMP_RUNTIME_CPA_GID"])
	if uidRaw != "" || gidRaw != "" {
		if uidRaw == "" || gidRaw == "" || !isDecimalDigits(uidRaw) || !isDecimalDigits(gidRaw) {
			return 0, 0, errors.New("CPAMP_RUNTIME_CPA_UID and CPAMP_RUNTIME_CPA_GID must both be positive decimal integers")
		}
		uid, errU := strconv.Atoi(uidRaw)
		gid, errG := strconv.Atoi(gidRaw)
		if errU != nil || errG != nil || uid <= 0 || gid <= 0 {
			return 0, 0, errors.New("CPAMP_RUNTIME_CPA_UID and CPAMP_RUNTIME_CPA_GID must be > 0")
		}
		return uid, gid, nil
	}

	if allowNonRoot && os.Geteuid() != RootUID {
		return os.Geteuid(), os.Getegid(), nil
	}

	cpaUser := firstNonEmptyString(strings.TrimSpace(envMap["CPAMP_CPA_USER"]), CPAUserName)
	if passwdBytes, err := os.ReadFile(DefaultPasswdPath); err == nil {
		if uid, gid, ok := lookupPasswdAccount(passwdBytes, cpaUser); ok && uid > 0 && gid > 0 {
			return uid, gid, nil
		}
	}
	return CPAUID, CPAGID, nil
}

func runNativeLauncher(opts LauncherCLIOptions, args []string, environ []string, hooks launcherRuntimeHooks) error {
	if err := checkNativeUpgradeSwapLock(opts.HomeDir); err != nil {
		return err
	}
	envMap := environSliceToMap(environ)
	getenv := func(k string) string { return envMap[k] }

	slotsEnabled := runtime.GOOS == "linux" || hooks.allowNonLinux

	expectedUID := RootUID
	checkRootGID := true
	if !slotsEnabled || (hooks.allowNonRoot && os.Geteuid() != RootUID) {
		expectedUID = os.Geteuid()
		checkRootGID = false
	}

	paths, err := resolveNativePathsAndAddrs(opts.HomeDir, envMap)
	if err != nil {
		return err
	}

	baseInfo, err := ResolveBaseInstallation(opts, expectedUID, getenv)
	if err != nil {
		return err
	}

	layout := ResolveRuntimeLayout(paths.DataDir, paths.RuntimeRoot, paths.TokenFile)
	layout.JournalPath = paths.JournalPath
	layout.SupervisorDir = filepath.Dir(paths.JournalPath)
	layout.ArtifactRoot = filepath.Join(layout.SupervisorDir, "artifacts")
	layout.ArtifactCPARoot = filepath.Join(layout.ArtifactRoot, "cpa")
	layout.LauncherTokenFile = paths.LauncherTokenFile

	var (
		store *SlotStore
		plan  *ArbitratedExecutionPlan
	)
	if err := ensureNativeNonSymlinkDir(paths.DataDir, 0o700); err != nil {
		return err
	}
	unlock, err := lockSlotInstance(paths.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	if slotsEnabled {
		store = NewSlotStoreWithOwner(layout.CPAMPRoot, layout.SlotsDir, layout.SlotStatePath, baseInfo.BaseEpoch, expectedUID, checkRootGID)
		plan, err = ArbitrateColdStart(ColdStartArbitrationInput{
			Base:       baseInfo,
			Store:      store,
			DataDir:    paths.DataDir,
			ManagerUID: expectedUID,
			ManagerGID: os.Getegid(),
			Args:       args,
			Environ:    environ,
			LogOut:     os.Stderr,
		})
		if err != nil {
			return err
		}
		if plan.ExecTarget != nil {
			return ExecuteProcessReplacement(plan.ExecTarget)
		}
	} else {
		// Base-only Native must not ignore an unfinished transaction.
		guard := NewSlotStoreWithOwner(layout.CPAMPRoot, layout.SlotsDir, layout.SlotStatePath, baseInfo.BaseEpoch, expectedUID, checkRootGID)
		state, _, err := guard.ReadSlotStateIfExists()
		if err != nil {
			return err
		}
		if isUnfinishedSlotState(state.State) || state.ActiveSlot != "" {
			return fmt.Errorf("cannot start base-only Native with slot state %q and active slot %q", state.State, state.ActiveSlot)
		}
		plan = &ArbitratedExecutionPlan{
			Base:                    baseInfo,
			SupervisorExecutable:    baseInfo.SupervisorExecutable,
			ManagerExecutable:       baseInfo.ManagerExecutable,
			IngressExecutable:       baseInfo.IngressExecutable,
			CPAExecutable:           baseInfo.CPAExecutable,
			SeedConfigPath:          baseInfo.SeedConfigPath,
			SeedLineagePath:         baseInfo.SeedLineagePath,
			CPAArtifactManifestPath: baseInfo.CPAArtifactManifestPath,
		}
	}

	rollbackPreSupervision := func(failureCode string, cause error, ctrlSrv *SlotControlServer) error {
		if ctrlSrv != nil {
			ctrlCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = ctrlSrv.Shutdown(ctrlCtx)
			cancel()
		}
		if !plan.TrialHold {
			return cause
		}
		return rollbackPreSupervisionTrialFailure(
			plan,
			paths.DataDir,
			expectedUID,
			os.Getegid(),
			args,
			environ,
			failureCode,
			cause,
		)
	}

	var cpaUID, cpaGID int
	if slotsEnabled {
		cpaUID, cpaGID, err = resolveNativeCPAIdentity(envMap, hooks.allowNonRoot)
		if err != nil {
			return rollbackPreSupervision(FailureCodeSupervisorStartupFailed, err, nil)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	stopNativeOrphanedCPAProcesses(paths.RunDir, paths.RuntimeCPAAddr, plan.CPAExecutable, layout.GatewayDir, layout.ArtifactCPARoot, cpaUID)
	if err := checkNativePortsAvailable(paths); err != nil {
		return rollbackPreSupervision(FailureCodeSupervisorStartupFailed, err, nil)
	}

	prepared, err := prepareNativeFilesystem(ctx, paths, layout, plan, cpaUID, cpaGID, slotsEnabled, envMap)
	if err != nil {
		return rollbackPreSupervision(FailureCodeSupervisorStartupFailed, err, nil)
	}
	if !slotsEnabled {
		prepared.SlotControlDisabled = true
	}

	timings := TimingConfig{
		TrialWatchdogTimeout:     hooks.trialTimeout,
		TrialStabilizationWindow: hooks.trialStabilizationWindow,
	}.withDefaults(getenv)

	var ctrlSrv *SlotControlServer
	if slotsEnabled {
		ctrlSrv, err = StartSlotControlServer(SlotControlConfig{
			ListenAddr:        paths.LauncherControlAddr,
			Mode:              LauncherModeNative,
			LauncherToken:     prepared.LauncherToken,
			Base:              plan.Base,
			RunningSlot:       plan.ActiveSlot,
			DataDir:           paths.DataDir,
			ManagerUID:        expectedUID,
			TrialHold:         plan.TrialHold,
			TrialTimeout:      timings.TrialWatchdogTimeout,
			Store:             store,
			DestinationRoot:   filepath.Join(prepared.SupervisorDir, "destination"),
			GatewayAuthDir:    prepared.GatewayAuthDir,
			ArchiveAddrPolicy: hooks.archiveAddrPolicy,
			ArchiveTLSRootCAs: hooks.archiveTLSRootCAs,
		})
		if err != nil {
			return rollbackPreSupervision(FailureCodeSupervisorStartupFailed, err, nil)
		}
		prepared.LauncherControlAddr = ctrlSrv.BoundAddr()
	}
	removeNativeChildStateFiles(paths.RunDir)
	_ = writeAtomicPrivateFile(filepath.Join(paths.RunDir, "cpa.address"), []byte(paths.RuntimeCPAAddr+"\n"), 0o600)
	_ = writeAtomicPrivateFile(filepath.Join(paths.RunDir, "launcher.drain"), []byte(fmt.Sprintf("%d\n", int(timings.DrainTimeout.Seconds()))), 0o600)
	_ = writeNativePIDRecord(paths.PIDFile, os.Getpid())

	var (
		pidsMu    sync.Mutex
		childPIDs = make(map[string]int, 3)
	)
	provStopCh := make(chan struct{})
	var provStopOnce sync.Once
	stopProvenanceLoop := func() {
		provStopOnce.Do(func() { close(provStopCh) })
	}
	defer stopProvenanceLoop()

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-provStopCh:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				pidsMu.Lock()
				supPID := childPIDs["supervisor"]
				pidsMu.Unlock()
				refreshNativeCPAProvenance(paths.RunDir, os.Getpid(), supPID, cpaUID)
			}
		}
	}()

	var preparedCopy PreparedRuntime
	if prepared != nil {
		preparedCopy = *prepared
	}
	mgrEnv, ingEnv := applyAdaptiveMemoryBudget(&preparedCopy, envMap, DetectEffectiveMemoryLimitBytes())
	supCfg := SupervisorConfig{
		SupervisorSpec: ChildSpec{
			Name:       "supervisor",
			Prefix:     "[supervisor] ",
			Executable: plan.SupervisorExecutable,
			Dir:        layout.GatewayDir,
			Env:        BuildSupervisorChildEnv(&preparedCopy, envMap),
			UID:        expectedUID,
			GID:        os.Getegid(),
			ClearSupp:  false,
		},
		ManagerSpec: ChildSpec{
			Name:       "manager",
			Prefix:     "[manager] ",
			Executable: plan.ManagerExecutable,
			Dir:        paths.DataDir,
			Env: BuildManagerChildEnvWithPublicAddr(
				&preparedCopy,
				paths.ManagerAddr,
				paths.RuntimeAddr,
				paths.IngressControlAddr,
				paths.IngressPublicAddr,
				mgrEnv,
			),
			UID:       expectedUID,
			GID:       os.Getegid(),
			ClearSupp: false,
			HasUmask:  true,
			Umask:     0o077,
		},
		IngressSpec: ChildSpec{
			Name:       "ingress",
			Prefix:     "[ingress] ",
			Executable: plan.IngressExecutable,
			Dir:        paths.HomeDir,
			Env: BuildIngressChildEnvWithAddrs(
				timings.DrainTimeout,
				paths.IngressPublicAddr,
				paths.ManagerAddr,
				paths.RuntimeCPAAddr,
				paths.IngressControlAddr,
				ingEnv,
			),
			UID:       expectedUID,
			GID:       os.Getegid(),
			ClearSupp: false,
		},
		ManagerHealthURL:     "http://" + paths.ManagerAddr + "/health",
		IngressPublicTCPAddr: NormalizeTCPProbeAddr(paths.IngressPublicAddr),
		IngressAdminTCPAddr:  paths.IngressControlAddr,
		Timings:              timings,
		Stdout:               os.Stdout,
		Stderr:               os.Stderr,
		SetCredentials:       false,
		NativeMode:           true,
		NativeRunDir:         paths.RunDir,
		SlotControl:          ctrlSrv,
		SlotStore:            store,
		DestinationRoot:      filepath.Join(prepared.SupervisorDir, "destination"),
		GatewayAuthDir:       prepared.GatewayAuthDir,
		BaseInstallRoot:      plan.Base.InstallRoot,
		BaseVersion:          plan.Base.BaseVersion,
		ActiveSlot:           plan.ActiveSlot,
		CurrentLauncherPath:  planCurrentLauncherPath(plan),
		LauncherArgs:         args,
		BaseEnviron:          environ,
		OnChildStart: func(name string, pid int) {
			pidsMu.Lock()
			childPIDs[name] = pid
			pidsMu.Unlock()
			switch name {
			case "supervisor":
				_ = writeNativePIDRecord(filepath.Join(paths.RunDir, "runtime-supervisor.pid"), pid)
				refreshNativeCPAProvenance(paths.RunDir, os.Getpid(), pid, cpaUID)
			case "manager":
				_ = writeNativePIDRecord(filepath.Join(paths.RunDir, "manager.pid"), pid)
			case "ingress":
				_ = writeNativePIDRecord(filepath.Join(paths.RunDir, "ingress.pid"), pid)
			}
		},
		OnAllReady: func() {
			pidsMu.Lock()
			supPID := childPIDs["supervisor"]
			mgrPID := childPIDs["manager"]
			ingPID := childPIDs["ingress"]
			pidsMu.Unlock()
			readyBody := fmt.Sprintf(
				"pid=%d\nruntime_supervisor_pid=%d\nmanager_pid=%d\ningress_pid=%d\n",
				os.Getpid(),
				supPID,
				mgrPID,
				ingPID,
			)
			_ = writeAtomicPrivateFile(filepath.Join(paths.RunDir, "launcher.ready"), []byte(readyBody), 0o600)
			refreshNativeCPAProvenance(paths.RunDir, os.Getpid(), supPID, cpaUID)
		},
		OnBeforeExec: func() {
			stopProvenanceLoop()
			removeNativeChildStateFiles(paths.RunDir)
			stopNativeOrphanedCPAProcesses(paths.RunDir, paths.RuntimeCPAAddr, plan.CPAExecutable, layout.GatewayDir, layout.ArtifactCPARoot, cpaUID)
		},
	}
	if !configureNativeListenerHandoff(&supCfg, paths.RuntimeAddr, preparedCopy.RuntimeToken) {
		supProbeClient := newLoopbackNoProxyHTTPClient(max(timings.ReadinessPollInterval*2, timings.TrialProbeTimeout))
		configureNativeSupervisorReadiness(&supCfg, paths.RuntimeAddr, preparedCopy.RuntimeToken, supProbeClient, &pidsMu, childPIDs)
	}

	if plan.TrialHold {
		supCfg.Trial = &TrialWatchdogConfig{
			baseInstallation:    plan.Base,
			Store:               store,
			ActiveSlot:          plan.ActiveSlot,
			LauncherToken:       prepared.LauncherToken,
			ManagerAddr:         paths.ManagerAddr,
			DataDir:             paths.DataDir,
			ManagerUID:          expectedUID,
			ManagerGID:          os.Getegid(),
			RollbackLauncherExe: plan.RollbackLauncherExe,
			RollbackManagerExe:  plan.RollbackManagerExe,
			BaseInstallRoot:     plan.Base.InstallRoot,
			BaseVersion:         plan.Base.BaseVersion,
			LauncherArgs:        args,
			BaseEnviron:         environ,
		}
	}

	if slotsEnabled {
		if err := configureUpgradeWorker(ctx, &supCfg); err != nil {
			stopProvenanceLoop()
			removeNativeChildStateFiles(paths.RunDir)
			_ = os.Remove(filepath.Join(paths.RunDir, "launcher.drain"))
			_ = os.Remove(paths.PIDFile)
			return rollbackPreSupervision(FailureCodeManagerStartupFailed, err, ctrlSrv)
		}
	}
	if err := configureBackfillReader(ctx, &supCfg); err != nil {
		stopProvenanceLoop()
		removeNativeChildStateFiles(paths.RunDir)
		_ = os.Remove(filepath.Join(paths.RunDir, "launcher.drain"))
		_ = os.Remove(paths.PIDFile)
		return rollbackPreSupervision(FailureCodeManagerStartupFailed, err, ctrlSrv)
	}
	tr, err := RunSupervisorWithSlotTransition(ctx, supCfg)
	stopProvenanceLoop()
	stop()
	if tr != nil {
		return ExecuteProcessReplacement(tr)
	}

	removeNativeChildStateFiles(paths.RunDir)
	_ = os.Remove(filepath.Join(paths.RunDir, "launcher.drain"))
	stopNativeOrphanedCPAProcesses(paths.RunDir, paths.RuntimeCPAAddr, plan.CPAExecutable, layout.GatewayDir, layout.ArtifactCPARoot, cpaUID)
	_ = os.Remove(paths.PIDFile)
	return err
}

func prepareNativeFilesystem(
	ctx context.Context,
	paths nativePathsAndAddrs,
	layout RuntimeLayout,
	plan *ArbitratedExecutionPlan,
	cpaUID, cpaGID int,
	slotsEnabled bool,
	envMap map[string]string,
) (*PreparedRuntime, error) {
	privateDirs := []string{
		paths.DataDir,
		paths.RunDir,
		paths.LogDir,
		filepath.Dir(paths.PIDFile),
		filepath.Dir(paths.LogFile),
		paths.RuntimeRoot,
		layout.SupervisorDir,
		layout.ArtifactRoot,
		layout.ArtifactCPARoot,
		filepath.Join(layout.SupervisorDir, "active"),
		filepath.Join(layout.SupervisorDir, "active", "cpa"),
		layout.GatewayDir,
		layout.GatewayAuthDir,
		layout.GatewayLogsDir,
		layout.GatewayPluginsDir,
		layout.TokenDir,
	}
	for _, d := range privateDirs {
		if err := ensureNativeNonSymlinkDir(d, 0o700); err != nil {
			return nil, err
		}
	}
	for _, slotDir := range []string{layout.CPAMPRoot, layout.SlotsDir} {
		if err := ensureNativeNonSymlinkDir(slotDir, 0o755); err != nil {
			return nil, err
		}
		if slotsEnabled && os.Geteuid() == RootUID {
			_ = os.Chown(slotDir, RootUID, RootGID)
		}
		_ = os.Chmod(slotDir, 0o755)
	}

	explicitToken := strings.TrimSpace(envMap["CPAMP_RUNTIME_TOKEN"])
	runtimeToken, err := prepareNativeSecretToken(paths.TokenFile, explicitToken, os.Geteuid())
	if err != nil {
		return nil, err
	}
	launcherToken, err := prepareNativeSecretToken(paths.LauncherTokenFile, "", os.Geteuid())
	if err != nil {
		return nil, err
	}

	if err := seedNativeGatewayConfig(layout.GatewayConfigPath, plan.SeedConfigPath, layout.GatewayDir, paths.RuntimeCPAAddr, paths.BootstrapKeyFile); err != nil {
		return nil, err
	}

	// Strip group/other permissions on top-level regular Manager files in DataDir before opening
	// 0:cpaGID 0710 directory traversal so unprivileged CPA processes cannot read Manager files.
	enablePrivSep := slotsEnabled && os.Geteuid() == RootUID && cpaUID > 0 && cpaGID > 0
	if err := tightenDataDirTopLevelRegularFiles(paths.DataDir, enablePrivSep); err != nil {
		return nil, err
	}

	rootPrivateSupervisorDirs := []string{
		filepath.Join(layout.SupervisorDir, "active"),
		filepath.Join(layout.SupervisorDir, "active", "cpa"),
	}
	for _, pd := range rootPrivateSupervisorDirs {
		if err := setNativeDirOwnerAndPermNoFollow(pd, RootUID, RootGID, 0o700, enablePrivSep); err != nil {
			return nil, err
		}
	}

	// Set 0:cpaGID 0710 traversal permissions on corridor directories while keeping Manager files and supervisor/active root-private.
	if enablePrivSep {
		traverseDirs := []string{
			paths.DataDir,
			paths.RuntimeRoot,
			layout.SupervisorDir,
			layout.ArtifactRoot,
			layout.ArtifactCPARoot,
		}
		for _, td := range traverseDirs {
			if err := setNativeDirOwnerAndPermNoFollow(td, RootUID, cpaGID, 0o710, true); err != nil {
				return nil, err
			}
		}
		if err := repairGatewayTreeNoFollowFD(ctx, layout, cpaUID, cpaGID); err != nil {
			return nil, err
		}
	}
	manifestPath := plan.CPAArtifactManifestPath
	if envManifest := strings.TrimSpace(envMap["CPAMP_CPA_ARTIFACT_MANIFEST"]); envManifest != "" {
		manifestPath = envManifest
	}
	runtimeIdentity := firstNonEmptyString(strings.TrimSpace(envMap["CPAMP_RUNTIME_IDENTITY"]), DefaultRuntimeIdentity)

	return &PreparedRuntime{
		Layout:                  layout,
		DataDir:                 paths.DataDir,
		RuntimeRoot:             paths.RuntimeRoot,
		SupervisorDir:           layout.SupervisorDir,
		ArtifactRoot:            layout.ArtifactRoot,
		ArtifactCPARoot:         layout.ArtifactCPARoot,
		JournalPath:             paths.JournalPath,
		GatewayDir:              layout.GatewayDir,
		GatewayAuthDir:          layout.GatewayAuthDir,
		GatewayLogsDir:          layout.GatewayLogsDir,
		GatewayPluginsDir:       layout.GatewayPluginsDir,
		GatewayConfigPath:       layout.GatewayConfigPath,
		TokenDir:                layout.TokenDir,
		TokenFile:               paths.TokenFile,
		RuntimeToken:            runtimeToken,
		LauncherTokenFile:       paths.LauncherTokenFile,
		LauncherToken:           launcherToken,
		CPAUID:                  cpaUID,
		CPAGID:                  cpaGID,
		ManagerUID:              os.Geteuid(),
		ManagerGID:              os.Getegid(),
		IngressUID:              os.Geteuid(),
		IngressGID:              os.Getegid(),
		RuntimeAddr:             paths.RuntimeAddr,
		RuntimeIdentity:         runtimeIdentity,
		CPAExecutablePath:       plan.CPAExecutable,
		CPAArtifactManifestPath: manifestPath,
		RuntimeCPAAddr:          paths.RuntimeCPAAddr,
		LauncherControlAddr:     paths.LauncherControlAddr,
		BaseInstallRoot:         plan.Base.InstallRoot,
		BaseVersion:             plan.Base.BaseVersion,
		RunningSlot:             plan.ActiveSlot,
		TrialHold:               plan.TrialHold,
	}, nil
}

func setNativeDirOwnerAndPermNoFollow(dir string, uid, gid int, perm uint32, chown bool) error {
	fd, _, err := openNoFollowDirFD(dir)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if chown {
		if err := unix.Fchown(fd, uid, gid); err != nil {
			return err
		}
	}
	return unix.Fchmod(fd, perm)
}

func tightenDataDirTopLevelRegularFiles(dataDir string, setRootOwner bool) error {
	dirFD, _, err := openNoFollowDirFD(dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dirFD) }()

	dupFD, err := unix.Dup(dirFD)
	if err != nil {
		return err
	}
	if _, fcntlErr := unix.FcntlInt(uintptr(dupFD), unix.F_SETFD, unix.FD_CLOEXEC); fcntlErr != nil {
		_ = unix.Close(dupFD)
		return fcntlErr
	}
	dirFile := os.NewFile(uintptr(dupFD), dataDir)
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return err
	}

	for _, entry := range entries {
		name := entry.Name()
		var st unix.Stat_t
		if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return err
		}
		if (uint32(st.Mode) & unix.S_IFMT) != unix.S_IFREG {
			continue
		}
		fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return err
		}
		var fst unix.Stat_t
		if err := unix.Fstat(fd, &fst); err != nil {
			_ = unix.Close(fd)
			return err
		}
		if (uint32(fst.Mode) & unix.S_IFMT) == unix.S_IFREG {
			if setRootOwner && (int(fst.Uid) != RootUID || int(fst.Gid) != RootGID) {
				if err := unix.Fchown(fd, RootUID, RootGID); err != nil {
					_ = unix.Close(fd)
					return err
				}
			}
			perm := uint32(fst.Mode) & 0o7777
			tightened := perm &^ 0o077
			if perm != tightened {
				if err := unix.Fchmod(fd, tightened); err != nil {
					_ = unix.Close(fd)
					return err
				}
			}
		}
		_ = unix.Close(fd)
	}
	return nil
}
func ensureNativeNonSymlinkDir(dir string, mode fs.FileMode) error {
	clean := filepath.Clean(dir)
	st, err := os.Lstat(clean)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(clean, mode); err != nil {
			return err
		}
		st, err = os.Lstat(clean)
		if err != nil {
			return err
		}
	}
	if st.Mode()&fs.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("refusing non-directory or symlinked runtime path: %s", clean)
	}
	return nil
}

func prepareNativeSecretToken(tokenFile, explicitToken string, expectedOwnerUID int) (string, error) {
	var tok string
	parentFD, _, dirErr := openNoFollowDirFD(filepath.Dir(tokenFile))
	if dirErr != nil {
		return "", dirErr
	}
	raw, st, readErr := readRegularFileAtNoFollow(parentFD, filepath.Base(tokenFile), 64*1024)
	_ = unix.Close(parentFD)
	if readErr == nil {
		if int(st.Uid) != expectedOwnerUID {
			return "", fmt.Errorf("secret token file %s owner uid %d != expected %d", tokenFile, st.Uid, expectedOwnerUID)
		}
		tok = string(raw)
		if err := validateRuntimeToken(tok); err != nil {
			return "", err
		}
		if explicitToken != "" && tok != explicitToken {
			return "", errors.New("Runtime transport secret mismatch")
		}
	} else if !errors.Is(readErr, unix.ENOENT) {
		return "", readErr
	}

	if tok == "" {
		candidate := explicitToken
		if candidate == "" {
			var buf [32]byte
			if _, err := rand.Read(buf[:]); err != nil {
				return "", err
			}
			candidate = hex.EncodeToString(buf[:])
		} else if err := validateRuntimeToken(candidate); err != nil {
			return "", err
		}
		if err := writeAtomicPrivateFile(tokenFile, []byte(candidate), 0o600); err != nil {
			return "", err
		}
		tok = candidate
	}
	if os.Geteuid() == RootUID {
		_ = os.Chown(tokenFile, RootUID, RootGID)
	}
	_ = os.Chmod(tokenFile, 0o600)
	return tok, nil
}

func writeNativePIDRecord(targetPIDFile string, pid int) error {
	if pid <= 0 {
		return nil
	}
	startMarker := queryProcessStartMarker(pid)
	exePath := queryProcessExecutable(pid)
	cmdLine := queryProcessCommandLine(pid)
	if startMarker == "" {
		return nil
	}
	body := fmt.Sprintf("pid=%d\nstart=%s\nbinary=%s\ncommand=%s\n", pid, startMarker, exePath, cmdLine)
	return writeAtomicPrivateFile(targetPIDFile, []byte(body), 0o600)
}

func queryProcessStartMarker(pid int) string {
	statPath := fmt.Sprintf("/proc/%d/stat", pid)
	if raw, err := os.ReadFile(statPath); err == nil {
		s := strings.TrimSpace(string(raw))
		// /proc/<pid>/stat has (comm) in field 2 which may contain spaces; slice past the last ')'.
		if rparen := strings.LastIndexByte(s, ')'); rparen >= 0 && rparen+2 < len(s) {
			rest := strings.Fields(s[rparen+2:])
			// Field 3 is rest[0], so field 22 is rest[19].
			if len(rest) >= 20 {
				return rest[19]
			}
		}
	}
	out, err := exec.Command("ps", "-ww", "-p", strconv.Itoa(pid), "-o", "lstart=").Output()
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

func queryProcessExecutable(pid int) string {
	procExe := fmt.Sprintf("/proc/%d/exe", pid)
	if resolved, err := filepath.EvalSymlinks(procExe); err == nil && resolved != "" {
		return resolved
	}
	if pid == os.Getpid() {
		if selfExe, err := os.Executable(); err == nil {
			if resolved, evalErr := filepath.EvalSymlinks(selfExe); evalErr == nil {
				return resolved
			}
			return selfExe
		}
	}
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-Fn").Output()
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "n/") {
				return strings.TrimPrefix(line, "n")
			}
		}
	}
	return ""
}

func queryProcessCommandLine(pid int) string {
	out, err := exec.Command("ps", "-ww", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func removeNativeChildStateFiles(runDir string) {
	for _, name := range []string{
		"launcher.ready",
		"runtime-supervisor.pid",
		"manager.pid",
		"ingress.pid",
	} {
		_ = os.Remove(filepath.Join(runDir, name))
	}
}

func refreshNativeCPAProvenance(runDir string, launcherPID, supPID, cpaUID int) {
	if supPID <= 0 {
		return
	}
	var lines []string
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, e := range entries {
			name := e.Name()
			if !isDecimalDigits(name) {
				continue
			}
			pid, convErr := strconv.Atoi(name)
			if convErr != nil || pid <= 1 || pid == launcherPID || pid == supPID {
				continue
			}
			ppid, uid, ok := readProcPPIDAndUID(pid)
			if !ok || ppid != supPID || (cpaUID > 0 && uid != cpaUID) {
				continue
			}
			startMarker := queryProcessStartMarker(pid)
			exePath := queryProcessExecutable(pid)
			if startMarker != "" {
				lines = append(lines, fmt.Sprintf("%d|%s|%s", pid, startMarker, exePath))
			}
		}
	} else if runtime.GOOS == "darwin" {
		lines = collectDarwinCPAProvenance(launcherPID, supPID)
	}
	if len(lines) > 0 {
		_ = writeAtomicPrivateFile(filepath.Join(runDir, "cpa-instance.provenance"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	}
}

func collectDarwinCPAProvenance(launcherPID, supPID int) []string {
	out, err := exec.Command("ps", "-eo", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	var lines []string
	for _, rawLine := range strings.Split(string(out), "\n") {
		fields := strings.Fields(rawLine)
		if len(fields) < 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 1 || pid == launcherPID || pid == supPID || ppid != supPID {
			continue
		}
		startMarker := queryProcessStartMarker(pid)
		exePath := queryProcessExecutable(pid)
		if startMarker != "" {
			lines = append(lines, fmt.Sprintf("%d|%s|%s", pid, startMarker, exePath))
		}
	}
	return lines
}
func readProcPPIDAndUID(pid int) (int, int, bool) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, 0, false
	}
	var (
		ppid    = -1
		uid     = -1
		hasPPID bool
		hasUID  bool
	)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "PPid:\t") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if v, err := strconv.Atoi(fields[1]); err == nil {
					ppid = v
					hasPPID = true
				}
			}
		} else if strings.HasPrefix(line, "Uid:\t") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if v, err := strconv.Atoi(fields[1]); err == nil {
					uid = v
					hasUID = true
				}
			}
		}
	}
	return ppid, uid, hasPPID && hasUID
}

func stopNativeOrphanedCPAProcesses(runDir, cpaAddr, cpaBin, gatewayDir, artifactsCPADir string, cpaUID int) {
	provFile := filepath.Join(runDir, "cpa-instance.provenance")
	raw, err := os.ReadFile(provFile)
	if err != nil {
		return
	}
	var targets []int
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 3)
		if len(parts) < 2 || !isDecimalDigits(parts[0]) {
			continue
		}
		pid, convErr := strconv.Atoi(parts[0])
		if convErr != nil || pid <= 1 {
			continue
		}
		if queryProcessStartMarker(pid) != parts[1] {
			continue
		}
		if cpaUID > 0 {
			if _, uid, ok := readProcPPIDAndUID(pid); ok && uid != cpaUID {
				continue
			}
		}
		exe := queryProcessExecutable(pid)
		if exe != "" && exe != cpaBin && !isPathWithin(exe, artifactsCPADir) && !isPathWithin(exe, gatewayDir) {
			continue
		}
		targets = append(targets, pid)
	}
	for _, pid := range targets {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		alive := false
		for _, pid := range targets {
			if syscall.Kill(pid, 0) == nil {
				alive = true
				break
			}
		}
		if !alive {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, pid := range targets {
		if syscall.Kill(pid, 0) == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	_ = os.Remove(provFile)
	_ = cpaAddr
}

func configureNativeSupervisorReadiness(
	cfg *SupervisorConfig,
	runtimeAddr string,
	runtimeToken string,
	supProbeClient *http.Client,
	pidsMu *sync.Mutex,
	childPIDs map[string]int,
) {
	if cfg == nil {
		return
	}
	cfg.SupervisorTCPAddr = runtimeAddr
	check := func(checkCtx context.Context) error {
		pidsMu.Lock()
		supPID := childPIDs["supervisor"]
		pidsMu.Unlock()
		if supPID <= 0 {
			return &probeError{Category: "proc_pid_invalid"}
		}
		return probeRuntimeSupervisorHTTPReadyErr(checkCtx, supProbeClient, runtimeAddr, runtimeToken)
	}
	cfg.SupervisorReadyCheckFunc = check
	cfg.SupervisorReadyFunc = func(checkCtx context.Context) bool {
		return check(checkCtx) == nil
	}
}
