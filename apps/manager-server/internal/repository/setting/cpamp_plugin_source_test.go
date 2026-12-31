package setting

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestCPAMPPluginSourceEnabledPersistence(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "settings.sqlite")
	db, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`create table settings(key text primary key, value text not null, updated_at_ms integer not null)`); err != nil {
		t.Fatal(err)
	}

	repo := New(db)
	ctx := context.Background()

	// Default when absent is (true, false, nil).
	enabled, found, err := repo.LoadCPAMPPluginSourceEnabled(ctx)
	if err != nil {
		t.Fatalf("LoadCPAMPPluginSourceEnabled absent err = %v", err)
	}
	if !enabled || found {
		t.Fatalf("absent = (%v, %v), want (true, false)", enabled, found)
	}

	// Persist false and read back.
	if err := repo.SaveCPAMPPluginSourceEnabled(ctx, false); err != nil {
		t.Fatalf("SaveCPAMPPluginSourceEnabled(false) err = %v", err)
	}
	enabled, found, err = repo.LoadCPAMPPluginSourceEnabled(ctx)
	if err != nil {
		t.Fatalf("LoadCPAMPPluginSourceEnabled after false err = %v", err)
	}
	if enabled || !found {
		t.Fatalf("after false = (%v, %v), want (false, true)", enabled, found)
	}

	// Persist true and read back.
	if err := repo.SaveCPAMPPluginSourceEnabled(ctx, true); err != nil {
		t.Fatalf("SaveCPAMPPluginSourceEnabled(true) err = %v", err)
	}
	enabled, found, err = repo.LoadCPAMPPluginSourceEnabled(ctx)
	if err != nil {
		t.Fatalf("LoadCPAMPPluginSourceEnabled after true err = %v", err)
	}
	if !enabled || !found {
		t.Fatalf("after true = (%v, %v), want (true, true)", enabled, found)
	}

	// Invalid JSON returns error.
	if _, err := db.Exec(`update settings set value = '{bad-json' where key = ?`, cpampPluginSourceKey); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.LoadCPAMPPluginSourceEnabled(ctx); err == nil {
		t.Fatal("expected error for corrupt JSON setting row")
	}
}
