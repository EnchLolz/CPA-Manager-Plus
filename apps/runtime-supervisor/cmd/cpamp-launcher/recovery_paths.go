//go:build unix

package main

import (
	"errors"
	"path/filepath"
	"strings"
)

// Read only deployment path hints. Older launchers pass the service environment
// through unchanged. Never open Manager configuration or derive paths from its
// contents: an unresolved override requires the operator's effective DB path.
const (
	recoveryDBEnv           = "USAGE_DB_PATH"
	recoveryDirEnv          = "USAGE_DATA_DIR"
	recoveryConfigEnv       = "CPAMP_CONFIG"
	recoveryLegacyConfigEnv = "CPA_MANAGER_CONFIG"
	recoveryDefaultDB       = "usage.sqlite"
)

func recoveryDataDir(env map[string]string) string {
	return firstNonEmptyString(strings.TrimSpace(env[recoveryDirEnv]), strings.TrimSpace(env["CPAMP_DATA_DIR"]))
}

func recoveryDatabasePath(env map[string]string, snapshotTarget string) (string, error) {
	db := strings.TrimSpace(env[recoveryDBEnv])
	if db == "" {
		if dir := recoveryDataDir(env); dir != "" {
			db = filepath.Join(dir, recoveryDefaultDB)
		} else if strings.TrimSpace(env[recoveryConfigEnv]) == "" && strings.TrimSpace(env[recoveryLegacyConfigEnv]) == "" {
			db = snapshotTarget
		}
	}
	if !filepath.IsAbs(db) || strings.HasSuffix(db, "/") || strings.Contains(db+"/", "/../") {
		return "", errors.New("slot recovery requires the original effective absolute database path; supply " + recoveryDBEnv)
	}
	return filepath.Clean(db), nil
}
