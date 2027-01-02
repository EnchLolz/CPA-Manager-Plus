package plugindir

import "testing"

func TestEffectiveConfigPluginDir(t *testing.T) {
	dir, found, err := EffectiveConfigPluginDir([]byte("plugins:\n  dir: /srv/gateway/plugins\n"))
	if err != nil || !found || dir != "/srv/gateway/plugins" {
		t.Fatalf("got (%q, %v, %v), want (/srv/gateway/plugins, true, nil)", dir, found, err)
	}

	dir, found, err = EffectiveConfigPluginDir([]byte("server:\n  port: 8317\n"))
	if err != nil || found || dir != "" {
		t.Fatalf("absent plugins.dir got (%q, %v, %v), want ('', false, nil)", dir, found, err)
	}

	if _, _, err := EffectiveConfigPluginDir([]byte("plugins:\n  dir: 123\n")); err == nil {
		t.Fatal("expected error for non-string plugins.dir")
	}
}
