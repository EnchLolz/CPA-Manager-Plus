package identityusage

import (
	"context"
	"math"
	"testing"

	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityusage"
)

// TestWindowsBillsGeminiReasoningTokens pins the canonical Gemini "thoughts"
// fixture through the identity usage window aggregation: input=100,
// cache_read=20, output=30, reasoning=10 at prompt=1, completion=4,
// cache_read=0.1 per 1M tokens. Prompt is input minus the cache-read bucket
// (80), so the cost is 80*1 + 20*0.1 + 30*4 + 10*4 = 242 micros. Without the
// reasoning tokens the old cost was 202 micros.
func TestWindowsBillsGeminiReasoningTokens(t *testing.T) {
	db, repo := setupTestDB(t)
	ctx := context.Background()
	hash := sha256Hex("gemini-reasoning-secret")
	insertIdentity(t, db, testKeyID, "active")
	insertStagedKey(t, db, testKeyID, hash)
	insertBinding(t, db, testKeyID, hash, 100, nil)

	if _, err := db.Exec(`insert into model_prices (model, prompt_per_1m, completion_per_1m, cache_per_1m, updated_at_ms)
		values ('gemini-2.5-pro', 1.0, 4.0, 0.1, 100)`); err != nil {
		t.Fatalf("insert model price: %v", err)
	}
	if _, err := db.Exec(`insert into usage_events
		(id, event_hash, request_id, timestamp_ms, timestamp, model, api_key_hash,
		 input_tokens, output_tokens, reasoning_tokens, cache_read_tokens, total_tokens, failed, created_at_ms)
		values (1, ?, 'r1', 1000, '2026-01-01T00:00:01Z', 'gemini-2.5-pro', ?, 100, 30, 10, 20, 140, 0, 100)`,
		eventHash(hash, 1), hash); err != nil {
		t.Fatalf("insert gemini reasoning event: %v", err)
	}
	insertProjection(t, db, 1, "mapped", testKeyID, hash, 1000)

	windows, err := repo.Windows(ctx, []ports.KeyRange{{APIKeyID: testKeyID, FromMS: 500}}, 5000)
	if err != nil {
		t.Fatalf("Windows: %v", err)
	}
	win := windows[testKeyID]
	if win.Totals.ReasoningTokens != 10 {
		t.Fatalf("Totals.ReasoningTokens = %d, want 10", win.Totals.ReasoningTokens)
	}
	if len(win.TopModels) != 1 || win.TopModels[0].EstimatedCostUSD == nil {
		t.Fatalf("TopModels = %+v, want one priced model", win.TopModels)
	}
	if got := math.Round(*win.TopModels[0].EstimatedCostUSD * 1_000_000); got != 242 {
		t.Fatalf("TopModels[0].EstimatedCostUSD = %.0f micros, want 242", got)
	}
	if win.EstimatedCostUSD == nil {
		t.Fatal("EstimatedCostUSD = nil, want 242 micros")
	}
	if got := math.Round(*win.EstimatedCostUSD * 1_000_000); got != 242 {
		t.Fatalf("EstimatedCostUSD = %.0f micros, want 242", got)
	}
}
