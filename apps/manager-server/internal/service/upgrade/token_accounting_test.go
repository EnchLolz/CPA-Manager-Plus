package upgrade

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	managersqlite "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

// TestReadPricingCellsBillsGeminiReasoningTokens pins the Gemini "thoughts"
// fixture through the reconciliation pricing cell reader: input=100,
// cache_read=20, output=30, reasoning=10 at prompt=1, completion=4,
// cache_read=0.1 per 1M tokens. Prompt is input minus the cache-read bucket
// (80), so the cost is 80*1 + 20*0.1 + 30*4 + 10*4 = 242 micros. Before the
// reasoning column was read the cell cost was 202 micros.
func TestReadPricingCellsBillsGeminiReasoningTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reconcile-pricing.sqlite")
	db, err := managersqlite.Open(path)
	if err != nil {
		t.Fatalf("open upgrade fixture: %v", err)
	}
	defer func() { _ = db.Close() }()

	prices := map[string]model.ModelPrice{
		"gemini-2.5-pro": {Prompt: 1, Completion: 4, Cache: 0.1, CacheRead: 0.1},
	}
	if _, err := db.Exec(`insert into model_prices (model, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_read_configured, updated_at_ms)
		values ('gemini-2.5-pro', 1.0, 4.0, 0.1, 0.1, 1, 1)`); err != nil {
		t.Fatalf("insert gemini model price: %v", err)
	}
	revision := fixturePricingRevision(prices)
	if _, err := db.Exec(`insert into usage_pricing_hourly_rollups_v1 (
		structure_revision, bucket_ms, model, billing_model, pricing_model, service_tier,
		context_threshold_tokens, failed, calls, input_tokens, output_tokens, reasoning_tokens,
		cache_read_tokens, total_tokens, updated_at_ms)
		values (?, ?, 'gemini-2.5-pro', 'gemini-2.5-pro', 'gemini-2.5-pro', 'default',
			0, 0, 1, 100, 30, 10, 20, 140, 1)`, revision, seededHourMS); err != nil {
		t.Fatalf("insert gemini pricing rollup: %v", err)
	}

	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin pricing read: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	cells, err := readPricingCells(context.Background(), tx, prices, revision)
	if err != nil {
		t.Fatalf("read pricing cells: %v", err)
	}
	if len(cells) != 1 {
		t.Fatalf("cells = %#v, want one gemini row", cells)
	}
	for key, cell := range cells {
		if key.model != "gemini-2.5-pro" {
			t.Fatalf("cell key = %#v, want gemini-2.5-pro", key)
		}
		if cell.reasoning != 10 {
			t.Fatalf("cell reasoning = %d, want 10", cell.reasoning)
		}
		if cell.costMicros != 242 {
			t.Fatalf("cell cost = %d micros, want 242", cell.costMicros)
		}
		if math.Abs(float64(cell.costMicros)-242) > 0.5 {
			t.Fatalf("cell cost = %d micros, want 242", cell.costMicros)
		}
	}
}
