//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

const slotRecoveryUsage = "cpamp-launcher slot-recover --mode=native --home=<original-installation> --confirm-stopped"
const dockerRecoveryUsage = "cpamp-launcher slot-recover --mode=docker --confirm-stopped"

// The directory identifies the instance even if the slot-state file is replaced.
// The lock is not inherited by services and is never evidence of their exit.
func lockSlotInstance(dataDir string) (func(), error) {
	fd, _, err := openNoFollowDirFD(dataDir)
	if err != nil {
		return nil, fmt.Errorf("open slot instance directory: %w", err)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("cannot exclusively lock slot instance %q: %w", dataDir, err)
	}
	return func() { _ = unix.Close(fd) }, nil
}

// Recovery uses the original installation's paths and ABI, not the location
// or release version of the compatible launcher invoked by the operator.
func runSlotRecovery(args, environ []string, hooks launcherRuntimeHooks) error {
	var confirmed bool
	var options []string
	for _, arg := range args {
		switch arg {
		case "--confirm-stopped":
			confirmed = true
		case "-h", "--help":
			fmt.Fprintln(os.Stdout, slotRecoveryUsage)
			fmt.Fprintln(os.Stdout, dockerRecoveryUsage)
			return nil
		default:
			options = append(options, arg)
		}
	}
	if !confirmed {
		return errors.New("stop the service and disable automatic restarts before using --confirm-stopped")
	}
	env := environSliceToMap(environ)
	getenv := func(k string) string { return env[k] }
	opts, err := ParseLauncherCLIArgs(options, getenv)
	if err != nil {
		return err
	}
	if opts.Mode == LauncherModeNativeUser {
		return errors.New("slot-recover is not supported in --mode=native-user; use stop, offline upgrade, or backup recovery")
	}
	if opts.ShowHelp || (opts.Mode == LauncherModeDocker && (opts.HomeDir != "" || !explicitDockerRecovery(options))) {
		return fmt.Errorf("expected %s or %s", slotRecoveryUsage, dockerRecoveryUsage)
	}
	if err := checkLauncherExecutionPrivilege(opts.Mode, hooks); err != nil {
		return err
	}
	var layout RuntimeLayout
	managerUID, managerGID := os.Geteuid(), os.Getegid()
	if opts.Mode == LauncherModeDocker {
		if root := getenv("CPAMP_BASE_INSTALL_ROOT"); root != "" && root != "/" {
			return errors.New("Docker recovery requires the original image root")
		}
		mountinfo, err := os.ReadFile(DefaultMountInfoPath)
		if err != nil {
			return err
		}
		layout = ResolveRuntimeLayout(DefaultDataDir, SelectRuntimeRoot(mountinfo), DefaultRuntimeTokenFile)
		if _, err := verifyStorageID(layout.DataDir, getenv("CPAMP_STORAGE_ID"), DefaultSystem()); err != nil {
			return err
		}
		managerUID, managerGID = ManagerUID, ManagerGID
	} else {
		if err := checkNativeUpgradeSwapLock(opts.HomeDir); err != nil {
			return err
		}
		paths, err := resolveNativePathsAndAddrs(opts.HomeDir, env)
		if err != nil {
			return err
		}
		if dir := recoveryDataDir(env); dir != "" && filepath.Clean(dir) != filepath.Clean(paths.DataDir) {
			return errors.New("Manager data directory conflicts with the native recovery instance; supply the original CPAMP_NATIVE_DATA_DIR")
		}
		layout = ResolveRuntimeLayout(paths.DataDir, paths.RuntimeRoot, paths.TokenFile)
	}
	uid := os.Geteuid()
	base, err := ResolveBaseInstallation(opts, uid, getenv)
	if err != nil {
		return err
	}
	unlock, err := lockSlotInstance(layout.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	store := NewSlotStoreWithOwner(layout.CPAMPRoot, layout.SlotsDir, layout.SlotStatePath, base.BaseEpoch, uid, runtime.GOOS == "linux" && !hooks.allowNonRoot)
	state, exists, err := store.ReadSlotStateIfExists()
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("no slot state found for this installation")
	}
	switch state.State {
	case SlotStateTrial, SlotStateDecided, SlotStateRecoveryRequired, SlotStateAwaitingGroupExit:
	default:
		return fmt.Errorf("slot state %q does not require offline recovery", state.State)
	}
	_, err = ArbitrateColdStart(ColdStartArbitrationInput{
		Base: base, Store: store, DataDir: layout.DataDir, ManagerUID: managerUID, ManagerGID: managerGID,
		Environ: environ, LogOut: os.Stderr, OfflineRecovery: true, ConfirmStopped: confirmed,
	})
	if err != nil {
		return err
	}
	// Never exec the returned plan. The service manager owns the next start.
	final, ok, err := store.ReadSlotStateIfExists()
	if err != nil {
		return err
	}
	if !ok || final.SchemaVersion != 1 || (final.State != SlotStateCommitted && final.State != SlotStateRolledBack) {
		return fmt.Errorf("slot recovery did not publish a stable state (state=%q)", final.State)
	}
	fmt.Fprintf(os.Stdout, "slot recovery complete: %s; service remains stopped\n", final.State)
	return nil
}

// Do not interpret an omitted mode as permission to recover /data.
func explicitDockerRecovery(options []string) bool {
	for i, arg := range options {
		if arg == "--mode=docker" || arg == "--mode" && i+1 < len(options) && options[i+1] == "docker" {
			return true
		}
	}
	return false
}
