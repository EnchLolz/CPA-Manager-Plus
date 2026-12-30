package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadConfigRequireTokenAndTokenFile(t *testing.T) {
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "ingress-control.token")
	if err := os.WriteFile(tokenPath, []byte("secret-user-token\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}

	envMap := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	// Require token without token must fail closed even on loopback.
	if _, err := loadConfig(envMap(map[string]string{
		"CPAMP_INGRESS_CONTROL_ADDR":          "127.0.0.1:18320",
		"CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN": "1",
	})); err == nil {
		t.Fatal("expected error when CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN=1 and no token is configured")
	}

	// Token file loads cleanly and sets requireControlToken=true.
	cfg, err := loadConfig(envMap(map[string]string{
		"CPAMP_INGRESS_CONTROL_ADDR":          "127.0.0.1:18320",
		"CPAMP_INGRESS_CONTROL_TOKEN_FILE":    tokenPath,
		"CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN": "1",
	}))
	if err != nil {
		t.Fatalf("loadConfig with valid token file: %v", err)
	}
	if !cfg.requireControlToken || cfg.controlToken != "secret-user-token" {
		t.Fatalf("got require=%v token=%q, want true / secret-user-token", cfg.requireControlToken, cfg.controlToken)
	}

	// Symlink token file must be rejected.
	linkPath := filepath.Join(dir, "link.token")
	if err := os.Symlink(tokenPath, linkPath); err == nil {
		if _, err := loadConfig(envMap(map[string]string{
			"CPAMP_INGRESS_CONTROL_ADDR":          "127.0.0.1:18320",
			"CPAMP_INGRESS_CONTROL_TOKEN_FILE":    linkPath,
			"CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN": "1",
		})); err == nil {
			t.Fatal("expected error for symlink token file")
		}
	}

	// Group/world readable token file must be rejected on Unix.
	if runtime.GOOS != "windows" {
		widePath := filepath.Join(dir, "wide.token")
		if err := os.WriteFile(widePath, []byte("secret-user-token\n"), 0o644); err != nil {
			t.Fatalf("write wide token file: %v", err)
		}
		if _, err := loadConfig(envMap(map[string]string{
			"CPAMP_INGRESS_CONTROL_ADDR":          "127.0.0.1:18320",
			"CPAMP_INGRESS_CONTROL_TOKEN_FILE":    widePath,
			"CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN": "1",
		})); err == nil {
			t.Fatal("expected error for world-readable token file")
		}
	}
}
