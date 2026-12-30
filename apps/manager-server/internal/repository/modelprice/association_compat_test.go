package modelprice

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

func TestLoadAllSupportsLegacySchemaWithoutAssociationMode(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = db.Close() }()

	stmts := []string{
		`create table model_prices (
			model text primary key,
			prompt_per_1m real not null,
			completion_per_1m real not null,
			cache_per_1m real not null,
			cache_read_per_1m real not null default 0,
			cache_creation_per_1m real not null default 0,
			prompt_configured integer not null default 0,
			completion_configured integer not null default 0,
			cache_read_configured integer not null default 0,
			cache_creation_configured integer not null default 0,
			source text not null default '',
			source_model_id text not null default '',
			raw_json text not null default '',
			updated_at_ms integer not null,
			synced_at_ms integer
		)`,
		`create table model_price_context_tiers (
			model text not null,
			threshold_tokens integer not null,
			prompt_per_1m real not null,
			completion_per_1m real not null,
			cache_per_1m real not null,
			cache_read_per_1m real not null default 0,
			cache_creation_per_1m real not null default 0,
			prompt_configured integer not null default 0,
			completion_configured integer not null default 0,
			cache_configured integer not null default 0,
			cache_read_configured integer not null default 0,
			cache_creation_configured integer not null default 0,
			primary key (model, threshold_tokens)
		)`,
		`create table model_price_service_tiers (
			model text not null,
			mode text not null,
			service_tier text not null,
			prompt_per_1m real not null,
			completion_per_1m real not null,
			cache_per_1m real not null,
			cache_read_per_1m real not null default 0,
			cache_creation_per_1m real not null default 0,
			prompt_configured integer not null default 0,
			completion_configured integer not null default 0,
			cache_configured integer not null default 0,
			cache_read_configured integer not null default 0,
			cache_creation_configured integer not null default 0,
			primary key (model, mode, service_tier)
		)`,
		`insert into model_prices (model, prompt_per_1m, completion_per_1m, cache_per_1m, source, source_model_id, updated_at_ms)
		 values
		 ('gpt-4', 1, 2, 0.1, 'models.dev', 'openai/gpt-4', 100),
		 ('custom', 3, 4, 0, 'manual', '', 200)`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}

	prices, err := New(db).LoadAll(ctx)
	if err != nil {
		t.Fatalf("LoadAll on legacy schema failed: %v", err)
	}
	if got := prices["gpt-4"].AssociationMode; got != model.ModelPriceAssociationAuto {
		t.Fatalf("gpt-4 associationMode = %q, want %q", got, model.ModelPriceAssociationAuto)
	}
	if got := prices["custom"].AssociationMode; got != model.ModelPriceAssociationManual {
		t.Fatalf("custom associationMode = %q, want %q", got, model.ModelPriceAssociationManual)
	}
}
