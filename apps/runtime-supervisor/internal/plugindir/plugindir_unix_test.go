//go:build unix

package plugindir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDestinationUsesGatewayPluginDir(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "destination")
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	gatewayAuth := filepath.Join(root, "gateway", "auth")
	wantPluginDir := filepath.Join(root, "gateway", "plugins")

	// Missing config.yaml returns (false, nil).
	used, err := DestinationUsesGatewayPluginDir(dest, gatewayAuth)
	if err != nil || used {
		t.Fatalf("missing config got (%v, %v), want (false, nil)", used, err)
	}

	// Matching plugins.dir returns (true, nil).
	cfg := filepath.Join(dest, "config.yaml")
	if err := os.WriteFile(cfg, []byte("plugins:\n  dir: "+wantPluginDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	used, err = DestinationUsesGatewayPluginDir(dest, gatewayAuth)
	if err != nil || !used {
		t.Fatalf("matching config got (%v, %v), want (true, nil)", used, err)
	}

	// Group-writable or world-writable config.yaml fails closed with ErrUnavailable.
	for _, badMode := range []os.FileMode{0o620, 0o666} {
		if err := os.Chmod(cfg, badMode); err != nil {
			t.Fatal(err)
		}
		if _, err := DestinationUsesGatewayPluginDir(dest, gatewayAuth); err == nil {
			t.Fatalf("expected mode %#o config.yaml to fail closed", badMode)
		}
	}
}
