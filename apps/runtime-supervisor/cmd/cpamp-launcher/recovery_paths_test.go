//go:build unix

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoveryDeploymentPaths(t *testing.T) {
	const snapshot = "/original/snapshot.db"
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"external override", map[string]string{recoveryDBEnv: " /other//store.db ", recoveryDirEnv: "/original"}, "/other/store.db"},
		{"directory precedence", map[string]string{recoveryDirEnv: "/original/", "CPAMP_DATA_DIR": "/other"}, filepath.Join("/original", recoveryDefaultDB)},
		{"legacy directory", map[string]string{"CPAMP_DATA_DIR": "/legacy"}, filepath.Join("/legacy", recoveryDefaultDB)},
		{"verified snapshot", nil, snapshot},
		{"unresolved config", map[string]string{recoveryConfigEnv: "/custom"}, ""},
		{"unresolved legacy config", map[string]string{recoveryLegacyConfigEnv: "/custom"}, ""},
		{"relative override", map[string]string{recoveryDBEnv: "relative.db"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := recoveryDatabasePath(tc.env, snapshot)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestOfflineRecoveryRejectsDifferentNativeInstance(t *testing.T) {
	fx := setupSubprocessNativeFixture(t, "v2.0.0-rc.2")
	args := []string{"--mode=native", "--home=" + fx.HomeDir, "--confirm-stopped"}
	hooks := launcherRuntimeHooks{allowNonRoot: true, allowNonLinux: true}
	err := runSlotRecovery(args, []string{recoveryDirEnv + "=" + t.TempDir()}, hooks)
	if err == nil || !strings.Contains(err.Error(), "conflicts with the native recovery instance") {
		t.Fatalf("accepted mismatched recovery root: %v", err)
	}
}
