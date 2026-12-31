package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func checkDockerRecoveryDomain() error {
	return checkDockerRecoveryProc(DefaultSystem())
}

func checkDockerRecoveryProc(sys System) error {
	self, err := validatePrivatePIDNamespaceAndProcfs(DefaultProcPath, sys)
	if err != nil {
		return err
	}
	// Before any service has started, there should be no other process in
	// this private domain. This includes CPA even if its UID/name changed.
	entries, err := sys.ReadDir(DefaultProcPath)
	if err != nil {
		return fmt.Errorf("inspect Docker recovery process domain: %w", err)
	}
	for _, entry := range entries {
		if name := entry.Name(); name != strconv.Itoa(self) && isDecimalDigits(name) {
			return fmt.Errorf("Docker recovery process domain still contains PID %s", name)
		}
	}
	return nil
}

func checkNativeRecoveryDomain() error {
	self := os.Getpid()
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return fmt.Errorf("read current cgroup: %w", err)
	}
	group, unit, err := recoverySystemdCgroup(string(data))
	if err != nil {
		return err
	}
	const cgroupRoot = "/sys/fs/cgroup"
	var stat unix.Statfs_t
	if err := unix.Statfs(cgroupRoot, &stat); err != nil || stat.Type != unix.CGROUP2_SUPER_MAGIC {
		return errors.New("native automatic recovery requires a readable systemd cgroup v2 hierarchy")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// Use the live system manager, not a guessed unit name or on-disk unit
	// file. Do not allow the instance environment to redirect the query.
	tool := "/usr/bin/systemctl"
	if _, err := os.Stat(tool); errors.Is(err, os.ErrNotExist) {
		tool = "/bin/systemctl"
	}
	cmd := exec.CommandContext(ctx, tool, "--system", "show", "--no-pager",
		"--property=Id,LoadState,MainPID,ControlGroup,KillMode,SendSIGKILL,FinalKillSignal,Delegate", "--", unit)
	cmd.Env = []string{"LC_ALL=C"}
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("query the current systemd service: %w", err)
	}
	if err := verifyRecoverySystemdUnit(string(raw), self, group, unit); err != nil {
		return err
	}
	return checkRecoveryCgroupMembers(filepath.Join(cgroupRoot, group), self)
}

func recoverySystemdCgroup(raw string) (string, string, error) {
	for _, line := range strings.Split(raw, "\n") {
		group, ok := strings.CutPrefix(line, "0::")
		if !ok {
			continue
		}
		unit := filepath.Base(group)
		if filepath.IsAbs(group) && filepath.Clean(group) == group && strings.HasSuffix(unit, ".service") {
			return group, unit, nil
		}
	}
	return "", "", errors.New("launcher is not the main process in a verifiable systemd service cgroup")
}

func verifyRecoverySystemdUnit(raw string, pid int, group, unit string) error {
	props := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if key, val, ok := strings.Cut(line, "="); ok {
			if _, duplicate := props[key]; duplicate {
				return errors.New("ambiguous systemd unit properties")
			}
			props[key] = val
		}
	}
	if props["Id"] != unit || props["LoadState"] != "loaded" || props["ControlGroup"] != group || props["MainPID"] != strconv.Itoa(pid) {
		return errors.New("systemd did not identify this launcher as the main process in its current service cgroup")
	}
	if (props["KillMode"] != "mixed" && props["KillMode"] != "control-group") || props["SendSIGKILL"] != "yes" ||
		(props["FinalKillSignal"] != "9" && props["FinalKillSignal"] != "SIGKILL") || props["Delegate"] != "no" {
		return errors.New("systemd unit requires KillMode=mixed or control-group, SendSIGKILL=yes, FinalKillSignal=SIGKILL, and Delegate=no for automatic recovery")
	}
	return nil
}

func checkRecoveryCgroupMembers(root string, self int) error {
	foundSelf := false
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(filepath.Join(path, "cgroup.procs"))
		if err != nil {
			return err
		}
		for _, field := range strings.Fields(string(data)) {
			if path != root || field != strconv.Itoa(self) {
				return errors.New("systemd service cgroup still contains another process")
			}
			foundSelf = true
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("inspect systemd recovery process domain: %w", err)
	}
	if !foundSelf {
		return errors.New("launcher is missing from systemd's current service cgroup")
	}
	return nil
}

func checkRecoveryProcessList(ctx context.Context, base BaseInstallationInfo, env map[string]string) error {
	proc := DefaultProcPath
	sys := DefaultSystem()
	magic, err := sys.StatfsType(proc)
	if err != nil || magic != ProcSuperMagic {
		return errors.New("recovery requires a visible procfs process list")
	}
	self := strconv.Itoa(os.Getpid())
	if link, err := os.Readlink(filepath.Join(proc, "self")); err != nil || link != self {
		return errors.New("recovery procfs does not describe the launcher's PID namespace")
	}
	mountID, err := sys.MountID(proc)
	if err != nil {
		return fmt.Errorf("inspect recovery procfs mount identity: %w", err)
	}
	mi := filepath.Join(proc, "self", "mountinfo")
	raw, err := os.ReadFile(mi)
	if err != nil {
		return fmt.Errorf("read recovery procfs mount information: %w", err)
	}
	if err := validateUnfilteredProcMountInfo(proc, mi, mountID, raw); err != nil {
		return err
	}
	entries, err := os.ReadDir(proc)
	if err != nil {
		return fmt.Errorf("read recovery process list: %w", err)
	}
	names := recoveryProcessNames(base, env)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		pid := entry.Name()
		if pid == self || !isDecimalDigits(pid) {
			continue
		}
		dir := filepath.Join(proc, pid)
		comm, err := os.ReadFile(filepath.Join(dir, "comm"))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect recovery process %s: %w", pid, err)
		}
		// comm can be truncated or customized; check the executable also
		// where the kernel permits it (e.g. dumpable, same-UID processes).
		exe, _ := os.Readlink(filepath.Join(dir, "exe"))
		if names[strings.TrimSpace(string(comm))] || names[filepath.Base(strings.TrimSuffix(exe, " (deleted)"))] {
			return fmt.Errorf("CPAMP or CPA process still present (PID %s)", pid)
		}
	}
	return nil
}
