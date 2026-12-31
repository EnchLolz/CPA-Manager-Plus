//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The caller holds the instance lock and has not started any service. The
// offline command must supply the original instance's layout and environment,
// not the current shell's defaults in place of the service's overrides.
func checkColdRecovery(in ColdStartArbitrationInput, state SlotState) error {
	if in.RecoveryCheck != nil {
		return in.RecoveryCheck(state)
	}
	if in.OfflineRecovery && !in.ConfirmStopped {
		return errors.New("slot recovery requires --confirm-stopped after stopping the original instance and all its services")
	}
	switch in.Base.Mode {
	case LauncherModeDocker:
		if err := checkDockerRecoveryDomain(); err != nil {
			return fmt.Errorf("cannot prove the Docker runtime is stopped for slot recovery: %w", err)
		}
	case LauncherModeNative:
		if !in.OfflineRecovery {
			if err := checkNativeRecoveryDomain(); err != nil {
				return fmt.Errorf("cannot prove the original instance is stopped: %w; stop it and run `cpamp-launcher slot-recover --mode=native --home=<original-installation> --confirm-stopped` with its original instance settings", err)
			}
		}
	default:
		return errors.New("slot recovery needs the original launcher mode")
	}
	if state.PendingSupervisorPGID != 0 || state.State == SlotStateAwaitingGroupExit {
		if err := confirmSupervisorGroupExit(state); err != nil {
			return err
		}
	}

	env := environSliceToMap(in.Environ)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var addrs []string
	switch in.Base.Mode {
	case LauncherModeNative:
		if !filepath.IsAbs(in.Base.InstallRoot) {
			return errors.New("slot recovery needs the original absolute native installation root")
		}
		paths, err := resolveNativePathsAndAddrs(in.Base.InstallRoot, env)
		if err != nil {
			return fmt.Errorf("resolve original native recovery endpoints: %w", err)
		}
		if err := checkRecoveryNativePIDRecords(paths, !in.OfflineRecovery); err != nil {
			return err
		}
		addrs = []string{paths.IngressPublicAddr, paths.RuntimeAddr, paths.ManagerAddr, paths.IngressControlAddr, paths.RuntimeCPAAddr, paths.LauncherControlAddr}
	case LauncherModeDocker:
		addrs = []string{DefaultIngressPublicAddr, DefaultRuntimeAddr, DefaultManagerAddr, DefaultIngressAdminAddr, DefaultRuntimeCPAAddr,
			envOrDefaultFromMap(env, "CPAMP_LAUNCHER_CONTROL_ADDR", DefaultLauncherControlAddr)}
	}
	if in.Base.Mode == LauncherModeNative {
		if err := checkRecoveryProcessList(ctx, in.Base, env); err != nil {
			return err
		}
	}
	if err := checkRecoveryEndpoints(ctx, addrs); err != nil {
		return err
	}
	return checkRecoveryDatabases(in, state, env)
}

func checkRecoveryEndpoints(ctx context.Context, addrs []string) error {
	for _, addr := range addrs {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("cannot confirm recovery endpoint %s is free: %w", addr, err)
		}
		if err := ln.Close(); err != nil {
			return fmt.Errorf("close recovery endpoint probe: %w", err)
		}
	}
	return nil
}

func checkRecoveryNativePIDRecords(paths nativePathsAndAddrs, verifiedMain bool) error {
	// A verified systemd MainPID survives exec into the candidate launcher.
	if err := checkRecoveryPIDRecord(paths.PIDFile, verifiedMain); err != nil {
		return err
	}
	for _, path := range []string{
		filepath.Join(paths.RunDir, "runtime-supervisor.pid"),
		filepath.Join(paths.RunDir, "manager.pid"),
		filepath.Join(paths.RunDir, "ingress.pid"),
	} {
		if err := checkRecoveryPIDRecord(path, false); err != nil {
			return err
		}
	}
	return nil
}

func checkRecoveryPIDRecord(path string, allowSelf bool) error {
	if !filepath.IsAbs(path) {
		return errors.New("slot recovery needs the original absolute PID file path")
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open recovery PID record: %w", err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("cannot inspect recovery PID record as a regular file")
	}
	// Current records begin with pid=; the legacy form is a bare PID.
	const maxRecordBytes = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(f, maxRecordBytes+1))
	if err != nil || len(raw) > maxRecordBytes {
		return errors.New("cannot read recovery PID record")
	}
	line, _, _ := strings.Cut(string(raw), "\n")
	pidText := strings.TrimPrefix(strings.TrimSpace(line), "pid=")
	pid, err := strconv.ParseInt(pidText, 10, 32)
	if err != nil || !isDecimalDigits(pidText) || pid <= 1 {
		return errors.New("invalid recovery PID record")
	}
	if allowSelf && int(pid) == os.Getpid() {
		return nil
	}
	// A reused PID, permission denial, or a process group whose leader has
	// already exited is a conflict, not evidence of a stopped instance.
	if !errors.Is(unix.Kill(int(pid), 0), unix.ESRCH) || !errors.Is(unix.Kill(-int(pid), 0), unix.ESRCH) {
		return fmt.Errorf("recovery PID record names a live or unverifiable PID/process group %d", pid)
	}
	return nil
}

func recoveryProcessNames(base BaseInstallationInfo, env map[string]string) map[string]bool {
	names := map[string]bool{}
	for _, exe := range []string{
		"cpamp", "cpamp-launcher", "cpamp-native-launcher", "cpamp-runtime-supervisor", "cpamp-ingress", "cli-proxy-api",
		base.LauncherExecutable, base.ManagerExecutable, base.SupervisorExecutable, base.IngressExecutable, base.CPAExecutable, env["CPAMP_CPA_EXECUTABLE"],
	} {
		if exe == "" {
			continue
		}
		name := filepath.Base(exe)
		names[name] = true
		if runtime.GOOS == "linux" && len(name) > 15 {
			names[name[:15]] = true // Linux TASK_COMM_LEN includes the terminator.
		}
	}
	return names
}

func checkRecoveryDatabases(in ColdStartArbitrationInput, state SlotState, env map[string]string) error {
	if !filepath.IsAbs(in.DataDir) {
		return errors.New("slot recovery needs the original absolute data directory")
	}
	var targetDB string
	if state.SnapshotDir != "" {
		uid := in.ManagerUID
		if uid == 0 && in.Store != nil {
			uid = in.Store.ExpectedUID
		}
		manifest, err := readValidatedManagerSnapshotManifest(state.SnapshotDir, in.DataDir, uid)
		if err != nil {
			return fmt.Errorf("validate snapshot before probing its recovery target: %w", err)
		}
		targetDB = manifest.TargetDBPath
		if err := probeRecoveryManagerLock(targetDB); err != nil {
			return err
		}
	}
	db, err := recoveryDatabasePath(env, targetDB)
	if err != nil {
		return err
	}
	if db == targetDB {
		return nil
	}
	return probeRecoveryManagerLock(db)
}

// Match Manager internal/processlock's canonical parent, .manager.lock marker,
// single-link regular-file checks and non-blocking exclusive flock. Launcher
// cannot import that internal package. Never create a marker here, and close
// the descriptor before restore, which takes the lock itself.
func probeRecoveryManagerLock(db string) (err error) {
	if !filepath.IsAbs(db) {
		return errors.New("slot recovery needs the original absolute Manager database path")
	}
	db = filepath.Clean(db)
	parent, err := filepath.EvalSymlinks(filepath.Dir(db))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve Manager database for recovery: %w", err)
	}
	db = filepath.Join(parent, filepath.Base(db))
	if st, err := os.Lstat(db); err == nil {
		stat, ok := st.Sys().(*syscall.Stat_t)
		if !st.Mode().IsRegular() || !ok || stat.Nlink != 1 {
			return errors.New("Manager database is not a single-link regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect Manager database for recovery: %w", err)
	}
	marker := db + ".manager.lock"
	before, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !before.Mode().IsRegular() {
		return errors.New("Manager database lock marker is not an inspectable regular file")
	}
	fd, err := unix.Open(marker, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open Manager database lock marker: %w", err)
	}
	file := os.NewFile(uintptr(fd), marker)
	defer func() { err = errors.Join(err, file.Close()) }()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return errors.New("Manager database lock marker changed while opening it")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("Manager database ownership lock is held or unverifiable: %w", err)
	}
	current, err := os.Lstat(marker)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(current, opened) {
		return errors.New("Manager database lock marker changed during recovery probe")
	}
	if stat, ok := current.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
		return errors.New("Manager database lock marker has hard-link aliases or unknown identity")
	}
	return nil
}
