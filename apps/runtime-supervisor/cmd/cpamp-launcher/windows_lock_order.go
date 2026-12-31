package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

type windowsStartupLockOps struct {
	BootstrapLockDir func(string) error
	AcquireLock      func(string) (io.Closer, error)
	EnsurePrivateDir func(string) error
}

type windowsLockTarget struct {
	Dir      string
	LockPath string
	sortKey  string
}

type multiLockCloser struct {
	closers []io.Closer
}

func (m *multiLockCloser) Close() error {
	var firstErr error
	for i := len(m.closers) - 1; i >= 0; i-- {
		if m.closers[i] == nil {
			continue
		}
		if err := m.closers[i].Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	m.closers = nil
	return firstErr
}

func canonicalWindowsPath(p string) string {
	cleaned := filepath.Clean(strings.TrimSpace(p))
	cleaned = strings.ReplaceAll(cleaned, "/", "\\")
	for len(cleaned) > 1 && strings.HasSuffix(cleaned, "\\") {
		if len(cleaned) == 3 && cleaned[1] == ':' {
			break
		}
		cleaned = strings.TrimSuffix(cleaned, "\\")
	}
	return strings.ToLower(cleaned)
}

func canonicalWindowsLockKey(lockPath string) string {
	return canonicalWindowsPath(lockPath)
}

func normalizeWindowsLockInputsWithAbs(
	runDir string,
	dataDir string,
	extraLockDirs []string,
	privateDirs []string,
	absFn func(string) (string, error),
) (string, string, []string, []string, error) {
	resolveOne := func(raw string) (string, error) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return "", nil
		}
		if absFn == nil {
			return filepath.Clean(trimmed), nil
		}
		resolved, err := absFn(trimmed)
		if err != nil {
			return "", fmt.Errorf("failed to resolve absolute path for %q: %w", raw, err)
		}
		return filepath.Clean(resolved), nil
	}

	absRunDir, err := resolveOne(runDir)
	if err != nil {
		return "", "", nil, nil, err
	}
	absDataDir, err := resolveOne(dataDir)
	if err != nil {
		return "", "", nil, nil, err
	}
	absExtra := make([]string, 0, len(extraLockDirs))
	for _, dir := range extraLockDirs {
		resolved, err := resolveOne(dir)
		if err != nil {
			return "", "", nil, nil, err
		}
		if resolved != "" {
			absExtra = append(absExtra, resolved)
		}
	}
	absPrivate := make([]string, 0, len(privateDirs))
	for _, dir := range privateDirs {
		resolved, err := resolveOne(dir)
		if err != nil {
			return "", "", nil, nil, err
		}
		if resolved != "" {
			absPrivate = append(absPrivate, resolved)
		}
	}
	return absRunDir, absDataDir, absExtra, absPrivate, nil
}

func buildWindowsLockTargets(runDir, dataDir string, extraLockDirs, privateDirs []string) []windowsLockTarget {
	type rawCandidate struct {
		dir      string
		lockFile string
	}

	candidates := make([]rawCandidate, 0, 2+len(extraLockDirs)+len(privateDirs))
	if trimmed := strings.TrimSpace(runDir); trimmed != "" {
		candidates = append(candidates, rawCandidate{dir: filepath.Clean(trimmed), lockFile: "launcher.lock"})
	}
	if trimmed := strings.TrimSpace(dataDir); trimmed != "" {
		candidates = append(candidates, rawCandidate{dir: filepath.Clean(trimmed), lockFile: ".cpamp-data.lock"})
	}
	for _, rawDir := range extraLockDirs {
		trimmed := strings.TrimSpace(rawDir)
		if trimmed == "" {
			continue
		}
		candidates = append(candidates, rawCandidate{dir: filepath.Clean(trimmed), lockFile: ".cpamp-dir.lock"})
	}
	for _, rawDir := range privateDirs {
		trimmed := strings.TrimSpace(rawDir)
		if trimmed == "" {
			continue
		}
		candidates = append(candidates, rawCandidate{dir: filepath.Clean(trimmed), lockFile: ".cpamp-dir.lock"})
	}

	// Deduplicate lock targets strictly by canonical FULL lock path and sort
	// deterministically so every directory in privateDirs/extraLockDirs gets a
	// stable per-directory .cpamp-dir.lock without descendant skipping or
	// parent collapsing, while preventing lock-order inversion deadlocks.
	seenLock := make(map[string]struct{}, len(candidates))
	targets := make([]windowsLockTarget, 0, len(candidates))
	for _, c := range candidates {
		lockPath := filepath.Join(c.dir, c.lockFile)
		lockKey := canonicalWindowsLockKey(lockPath)
		if _, dup := seenLock[lockKey]; dup {
			continue
		}
		seenLock[lockKey] = struct{}{}
		targets = append(targets, windowsLockTarget{
			Dir:      c.dir,
			LockPath: lockPath,
			sortKey:  lockKey,
		})
	}
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].sortKey < targets[j].sortKey
	})
	return targets
}

// prepareWindowsPrivateDirsUnderLock bootstraps each distinct lock directory
// minimally without modifying any DACLs, acquires exclusive locks on runDir
// (launcher.lock), dataDir (.cpamp-data.lock), and every distinct directory in
// extraLockDirs and privateDirs (.cpamp-dir.lock) in deterministic sorted
// full-lock-path order, and only then applies protected private-directory DACLs
// to privateDirs. If any lock or EnsurePrivateDir call fails, all
// already-acquired locks are closed in reverse order before returning the error.
func prepareWindowsPrivateDirsUnderLock(
	runDir string,
	dataDir string,
	extraLockDirs []string,
	privateDirs []string,
	ops windowsStartupLockOps,
) (io.Closer, error) {
	if ops.BootstrapLockDir == nil || ops.AcquireLock == nil || ops.EnsurePrivateDir == nil {
		return nil, errors.New("windows startup lock ops are incomplete")
	}
	targets := buildWindowsLockTargets(runDir, dataDir, extraLockDirs, privateDirs)
	if len(targets) == 0 {
		return nil, errors.New("at least one lock directory is required")
	}
	bootstrappedDirs := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		dirKey := canonicalWindowsPath(target.Dir)
		if _, done := bootstrappedDirs[dirKey]; done {
			continue
		}
		bootstrappedDirs[dirKey] = struct{}{}
		if err := ops.BootstrapLockDir(target.Dir); err != nil {
			return nil, err
		}
	}
	held := make([]io.Closer, 0, len(targets))
	closeHeld := func() {
		for i := len(held) - 1; i >= 0; i-- {
			if held[i] != nil {
				_ = held[i].Close()
			}
		}
	}
	for _, target := range targets {
		lock, err := ops.AcquireLock(target.LockPath)
		if err != nil {
			closeHeld()
			return nil, fmt.Errorf("another cpamp-launcher instance is already running (%s): %w", target.LockPath, err)
		}
		held = append(held, lock)
	}
	for _, dir := range privateDirs {
		if err := ops.EnsurePrivateDir(dir); err != nil {
			closeHeld()
			return nil, err
		}
	}
	if len(held) == 1 {
		return held[0], nil
	}
	return &multiLockCloser{closers: held}, nil
}
