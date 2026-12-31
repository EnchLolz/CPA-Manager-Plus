package freshrouting

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
)

func TestIngressControlTokenFromEnvFileAndRequirement(t *testing.T) {
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "ingress-control.token")
	if err := os.WriteFile(tokFile, []byte("file-secret-token\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}

	t.Setenv(IngressControlTokenEnv, "")
	t.Setenv(IngressControlTokenFileEnv, tokFile)
	if got := IngressControlTokenFromEnv(); got != "file-secret-token" {
		t.Fatalf("IngressControlTokenFromEnv() = %q, want file-secret-token", got)
	}

	// Explicit env takes precedence over file.
	t.Setenv(IngressControlTokenEnv, "env-secret-token")
	if got := IngressControlTokenFromEnv(); got != "env-secret-token" {
		t.Fatalf("IngressControlTokenFromEnv() with env override = %q, want env-secret-token", got)
	}

	// Symlink file is rejected.
	linkPath := filepath.Join(dir, "link.token")
	if err := os.Symlink(tokFile, linkPath); err == nil {
		t.Setenv(IngressControlTokenEnv, "")
		t.Setenv(IngressControlTokenFileEnv, linkPath)
		if got := IngressControlTokenFromEnv(); got != "" {
			t.Fatalf("expected empty token for symlink, got %q", got)
		}
	}

	// Wide-perm file is rejected on Unix.
	if runtime.GOOS != "windows" {
		wideFile := filepath.Join(dir, "wide.token")
		if err := os.WriteFile(wideFile, []byte("wide-secret\n"), 0o644); err != nil {
			t.Fatalf("write wide file: %v", err)
		}
		t.Setenv(IngressControlTokenEnv, "")
		t.Setenv(IngressControlTokenFileEnv, wideFile)
		if got := IngressControlTokenFromEnv(); got != "" {
			t.Fatalf("expected empty token for world-readable file, got %q", got)
		}
	}

	t.Setenv(IngressControlRequireTokenEnv, "")
	t.Setenv(DeploymentProfileEnv, "")
	if IngressControlTokenRequiredFromEnv() {
		t.Fatal("expected IngressControlTokenRequiredFromEnv() false by default")
	}
	t.Setenv(DeploymentProfileEnv, ProfileLinuxUserExternal)
	if !IngressControlTokenRequiredFromEnv() {
		t.Fatal("expected IngressControlTokenRequiredFromEnv() true for linux-user-external")
	}
}

func TestOperationViewWithProfile(t *testing.T) {
	op := bootstrap.FreshOperation{
		Version:  1,
		Revision: 1,
	}
	plain := OperationViewWithProfile(op, "")
	if plain.DeploymentProfile != "" || len(plain.AllowedStrategies) != 0 {
		t.Fatalf("default profile should omit deploymentProfile/allowedStrategies, got %+v", plain)
	}

	userExt := OperationViewWithProfile(op, ProfileLinuxUserExternal)
	if userExt.DeploymentProfile != ProfileLinuxUserExternal {
		t.Fatalf("DeploymentProfile = %q, want %q", userExt.DeploymentProfile, ProfileLinuxUserExternal)
	}
	if len(userExt.AllowedStrategies) != 1 || userExt.AllowedStrategies[0] != string(bootstrap.ConnectExternal) {
		t.Fatalf("AllowedStrategies = %v, want [%s]", userExt.AllowedStrategies, bootstrap.ConnectExternal)
	}
}
