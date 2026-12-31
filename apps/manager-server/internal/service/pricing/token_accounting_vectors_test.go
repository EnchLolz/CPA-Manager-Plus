package pricing

import (
	"math"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

// TestTokenAccountingConversionVectors162Parity locks Go-side parity against
// docs/plan/research/engineering/token-accounting-conversion-vectors.json
// (TA-C04, TA-C10, and the Gemini thoughts 202 vs 242 micros contract).
func TestTokenAccountingConversionVectors162Parity(t *testing.T) {
	// Default vector fixture price: USD 1 / 0.1 / 1.25 / 4 per 1M tokens.
	fixturePrice := model.ModelPrice{
		Prompt:                  1.0,
		Cache:                   0.1,
		CacheRead:               0.1,
		CacheReadConfigured:     true,
		CacheCreation:           1.25,
		CacheCreationConfigured: true,
		Completion:              4.0,
	}

	t.Run("TA-C04 weak label cannot override corroborated canonical v2 breakdown", func(t *testing.T) {
		raw := `{
			"model": "claude-alias",
			"tokens": {
				"input_tokens": 100,
				"output_tokens": 40,
				"cache_read_tokens": 20,
				"cache_creation_tokens": 0,
				"reasoning_tokens": 10,
				"total_tokens": 140
			},
			"accounting_version": 2,
			"token_breakdown": {
				"schema_version": 2,
				"quality": "complete",
				"unclassified_tokens": 0,
				"total_tokens": 140,
				"input": {
					"total_tokens": 100,
					"uncached_tokens": 80,
					"cache_read_tokens": 20,
					"cache_write_tokens": 0
				},
				"output": {
					"total_tokens": 40,
					"non_reasoning_tokens": 30,
					"reasoning_tokens": 10
				}
			}
		}`
		ev, err := usage.NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatalf("NormalizeRaw TA-C04: %v", err)
		}
		if ev.CacheInputMode != usage.CacheInputModeIncluded ||
			ev.NormalizedUncachedInputTokens != 80 ||
			ev.NormalizedTotalInputTokens != 100 ||
			ev.NormalizedCacheReadTokens != 20 ||
			ev.TotalTokens != 140 {
			t.Fatalf("TA-C04 normalized = (mode=%q, U=%d, I=%d, R=%d, T=%d), want (included_in_input, 80, 100, 20, 140)",
				ev.CacheInputMode, ev.NormalizedUncachedInputTokens, ev.NormalizedTotalInputTokens, ev.NormalizedCacheReadTokens, ev.TotalTokens)
		}
		hitNum, hitDen := usage.CacheHitTotals(ev.Model, ev.NormalizedTotalInputTokens, 0, ev.NormalizedCacheReadTokens, ev.NormalizedCacheCreationTokens)
		if hitNum != 20 || hitDen != 100 {
			t.Fatalf("TA-C04 hit = [%d, %d], want [20, 100]", hitNum, hitDen)
		}
		cost := CostForModel(ev.Model, ModelTokens{
			InputTokens:         ev.NormalizedTotalInputTokens,
			OutputTokens:        ev.OutputTokens,
			ReasoningTokens:     ev.ReasoningTokens,
			CacheReadTokens:     ev.NormalizedCacheReadTokens,
			CacheCreationTokens: ev.NormalizedCacheCreationTokens,
		}, map[string]model.ModelPrice{"claude-alias": fixturePrice})
		if gotMicros := int64(math.Round(cost * 1_000_000)); gotMicros != 242 {
			t.Fatalf("TA-C04 costMicros = %d, want 242", gotMicros)
		}
	})

	t.Run("Gemini thoughts separate reasoning bills 242 micros not 202 micros", func(t *testing.T) {
		raw := `{
			"model": "gemini-2.5-pro",
			"provider": "gemini",
			"tokens": {
				"input_tokens": 100,
				"output_tokens": 30,
				"reasoning_tokens": 10,
				"cache_read_tokens": 20,
				"cache_creation_tokens": 0
			}
		}`
		ev, err := usage.NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatalf("NormalizeRaw Gemini thoughts: %v", err)
		}
		if ev.NormalizedTotalInputTokens != 100 || ev.TotalTokens != 140 {
			t.Fatalf("Gemini thoughts normalized = (I=%d, T=%d), want (100, 140)", ev.NormalizedTotalInputTokens, ev.TotalTokens)
		}
		cost := CostForModel(ev.Model, ModelTokens{
			InputTokens:         ev.NormalizedTotalInputTokens,
			OutputTokens:        ev.OutputTokens,
			ReasoningTokens:     ev.ReasoningTokens,
			CacheReadTokens:     ev.NormalizedCacheReadTokens,
			CacheCreationTokens: ev.NormalizedCacheCreationTokens,
		}, map[string]model.ModelPrice{"gemini-2.5-pro": fixturePrice})
		if gotMicros := int64(math.Round(cost * 1_000_000)); gotMicros != 242 {
			t.Fatalf("Gemini thoughts costMicros = %d, want 242 (old bug was 202)", gotMicros)
		}
	})

	t.Run("TA-C10 price revision locked vs current valuation", func(t *testing.T) {
		tokens := ModelTokens{
			InputTokens:     100,
			OutputTokens:    40,
			CacheReadTokens: 20,
		}
		oldPrices := map[string]model.ModelPrice{"gpt-5": fixturePrice}
		newPrices := map[string]model.ModelPrice{
			"gpt-5": {
				Prompt:                  2.0,
				Cache:                   0.2,
				CacheRead:               0.2,
				CacheReadConfigured:     true,
				CacheCreation:           1.25,
				CacheCreationConfigured: true,
				Completion:              8.0,
			},
		}
		if got := int64(math.Round(CostForModel("gpt-5", tokens, oldPrices) * 1_000_000)); got != 242 {
			t.Fatalf("TA-C10 old rate costMicros = %d, want 242", got)
		}
		if got := int64(math.Round(CostForModel("gpt-5", tokens, newPrices) * 1_000_000)); got != 484 {
			t.Fatalf("TA-C10 new rate costMicros = %d, want 484", got)
		}
	})

	// v2 compatibility projection of TA-C03 (prior to TA-3 unknown-vs-zero split): omitted reasoning defaults to 0 while uniform output rate bills all 40 output tokens.
	t.Run("TA-C03 v2 compatibility projection bills uniform output rate (242 micros)", func(t *testing.T) {
		raw := `{
			"model": "gpt-5",
			"provider": "openai",
			"tokens": {
				"input_tokens": 100,
				"output_tokens": 40,
				"cache_read_tokens": 20,
				"cache_creation_tokens": 0
			}
		}`
		ev, err := usage.NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatalf("NormalizeRaw TA-C03: %v", err)
		}
		if ev.NormalizedTotalInputTokens != 100 || ev.OutputTokens != 40 || ev.ReasoningTokens != 0 || ev.TotalTokens != 140 {
			t.Fatalf("TA-C03 normalized = (I=%d O=%d Q=%d T=%d), want (100, 40, 0, 140)",
				ev.NormalizedTotalInputTokens, ev.OutputTokens, ev.ReasoningTokens, ev.TotalTokens)
		}
		hitNum, hitDen := usage.CacheHitTotals(ev.Model, ev.NormalizedTotalInputTokens, 0, ev.NormalizedCacheReadTokens, ev.NormalizedCacheCreationTokens)
		if hitNum != 20 || hitDen != 100 {
			t.Fatalf("TA-C03 hit = [%d, %d], want [20, 100]", hitNum, hitDen)
		}
		cost := CostForModel(ev.Model, ModelTokens{
			InputTokens:         ev.NormalizedTotalInputTokens,
			OutputTokens:        ev.OutputTokens,
			ReasoningTokens:     ev.ReasoningTokens,
			CacheReadTokens:     ev.NormalizedCacheReadTokens,
			CacheCreationTokens: ev.NormalizedCacheCreationTokens,
		}, map[string]model.ModelPrice{"gpt-5": fixturePrice})
		if gotMicros := int64(math.Round(cost * 1_000_000)); gotMicros != 242 {
			t.Fatalf("TA-C03 costMicros = %d, want 242", gotMicros)
		}
	})

	// v2 compatibility projection of TA-C15 (prior to TA-3 unknown-vs-zero split): reported total-only preserves total=123 without fabricating billable input or cost.
	t.Run("TA-C15 v2 compatibility projection preserves reported total without fabricating cost", func(t *testing.T) {
		raw := `{
			"model": "gpt-5",
			"provider": "openai",
			"tokens": {
				"total_tokens": 123
			}
		}`
		ev, err := usage.NormalizeRaw([]byte(raw))
		if err != nil {
			t.Fatalf("NormalizeRaw TA-C15: %v", err)
		}
		if ev.TotalTokens != 123 || ev.NormalizedTotalInputTokens != 0 || ev.NormalizedUncachedInputTokens != 0 || ev.OutputTokens != 0 {
			t.Fatalf("TA-C15 normalized = (T=%d I=%d U=%d O=%d), want (123, 0, 0, 0)",
				ev.TotalTokens, ev.NormalizedTotalInputTokens, ev.NormalizedUncachedInputTokens, ev.OutputTokens)
		}
		hitNum, hitDen := usage.CacheHitTotals(ev.Model, ev.NormalizedTotalInputTokens, 0, ev.NormalizedCacheReadTokens, ev.NormalizedCacheCreationTokens)
		if hitNum != 0 || hitDen != 0 {
			t.Fatalf("TA-C15 hit = [%d, %d], want [0, 0]", hitNum, hitDen)
		}
		cost := CostForModel(ev.Model, ModelTokens{
			InputTokens:         ev.NormalizedTotalInputTokens,
			OutputTokens:        ev.OutputTokens,
			ReasoningTokens:     ev.ReasoningTokens,
			CacheReadTokens:     ev.NormalizedCacheReadTokens,
			CacheCreationTokens: ev.NormalizedCacheCreationTokens,
		}, map[string]model.ModelPrice{"gpt-5": fixturePrice})
		if cost != 0 {
			t.Fatalf("TA-C15 cost = %f, want 0", cost)
		}
	})
}
