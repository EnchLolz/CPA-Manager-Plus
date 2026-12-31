//go:build unix && !linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func checkDockerRecoveryDomain() error {
	return errors.New("automatic Docker recovery requires Linux")
}

func checkNativeRecoveryDomain() error {
	return errors.New("automatic native recovery requires a Linux systemd service")
}

func checkRecoveryProcessList(ctx context.Context, base BaseInstallationInfo, env map[string]string) error {
	// Use the executable name, not arguments or the process environment.
	cmd := exec.CommandContext(ctx, "/bin/ps", "-Aww", "-o", "pid=", "-o", "comm=")
	cmd.Env = []string{"LC_ALL=C"}
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("inspect recovery process list: %w", err)
	}
	return checkRecoveryProcessNames(string(raw), os.Getpid(), recoveryProcessNames(base, env))
}

func checkRecoveryProcessNames(raw string, self int, names map[string]bool) error {
	seenSelf := false
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		split := strings.IndexAny(line, " \t")
		if split < 1 {
			return errors.New("cannot interpret recovery process list")
		}
		pid, err := strconv.Atoi(line[:split])
		comm := strings.TrimSpace(line[split:])
		if err != nil || pid < 0 || comm == "" {
			return errors.New("cannot interpret recovery process list")
		}
		if pid == self {
			seenSelf = true
			continue
		}
		if names[filepath.Base(comm)] {
			return fmt.Errorf("CPAMP or CPA process still present (PID %d)", pid)
		}
	}
	if !seenSelf {
		return errors.New("recovery process list does not contain this launcher")
	}
	return nil
}
