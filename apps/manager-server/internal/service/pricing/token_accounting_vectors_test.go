package pricing

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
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

func TestSharedUsagePricingParityVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../../../tests/fixtures/usage-pricing-parity-vectors.json")
	if err != nil {
		t.Fatalf("read shared parity vectors: %v", err)
	}
	var doc struct {
		SchemaVersion int `json:"schemaVersion"`
		Vectors       []struct {
			ID             string                      `json:"id"`
			Description    string                      `json:"description"`
			Model          string                      `json:"model"`
			ResolvedModel  string                      `json:"resolvedModel"`
			RequestedModel string                      `json:"requestedModel"`
			ServiceTier    string                      `json:"serviceTier"`
			Tokens         ModelTokens                 `json:"tokens"`
			Prices         map[string]model.ModelPrice `json:"prices"`
			Expected       struct {
				Cost              float64    `json:"cost"`
				Matched           bool       `json:"matched"`
				Complete          bool       `json:"complete"`
				Status            CostStatus `json:"status"`
				FallbackReasons   []string   `json:"fallbackReasons"`
				MissingComponents []string   `json:"missingComponents"`
			} `json:"expected"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal shared parity vectors: %v", err)
	}
	if len(doc.Vectors) == 0 {
		t.Fatal("shared parity vectors fixture is empty")
	}

	normalizeSlice := func(in []string) []string {
		if len(in) == 0 {
			return []string{}
		}
		return in
	}

	for _, vec := range doc.Vectors {
		t.Run(vec.ID, func(t *testing.T) {
			candidates := []string{vec.ResolvedModel, vec.Model, vec.RequestedModel}
			got := EvaluateCostForModelCandidatesWithServiceTier(candidates, vec.ServiceTier, vec.Tokens, vec.Prices)
			if math.IsNaN(got.Cost) || math.IsInf(got.Cost, 0) || math.Abs(got.Cost-vec.Expected.Cost) > 1e-9 {
				t.Fatalf("cost = %.12f, want %.12f (%s)", got.Cost, vec.Expected.Cost, vec.Description)
			}
			if got.Matched != vec.Expected.Matched {
				t.Fatalf("matched = %v, want %v", got.Matched, vec.Expected.Matched)
			}
			if got.Complete != vec.Expected.Complete {
				t.Fatalf("complete = %v, want %v", got.Complete, vec.Expected.Complete)
			}
			if got.Status != vec.Expected.Status {
				t.Fatalf("status = %q, want %q", got.Status, vec.Expected.Status)
			}
			if !reflect.DeepEqual(normalizeSlice(got.FallbackReasons), normalizeSlice(vec.Expected.FallbackReasons)) {
				t.Fatalf("fallbackReasons = %v, want %v", got.FallbackReasons, vec.Expected.FallbackReasons)
			}
			if !reflect.DeepEqual(normalizeSlice(got.MissingComponents), normalizeSlice(vec.Expected.MissingComponents)) {
				t.Fatalf("missingComponents = %v, want %v", got.MissingComponents, vec.Expected.MissingComponents)
			}

			numeric := CostForModelCandidatesWithServiceTier(candidates, vec.ServiceTier, vec.Tokens, vec.Prices)
			if math.IsNaN(numeric) || math.IsInf(numeric, 0) || math.Abs(numeric-vec.Expected.Cost) > 1e-9 {
				t.Fatalf("CostForModelCandidatesWithServiceTier = %.12f, want %.12f", numeric, vec.Expected.Cost)
			}

			sumCost, sumComplete, sumStatus := EvaluateCostSummaryForModelCandidatesWithServiceTier(candidates, vec.ServiceTier, vec.Tokens, vec.Prices)
			if math.IsNaN(sumCost) || math.IsInf(sumCost, 0) || math.Abs(sumCost-vec.Expected.Cost) > 1e-9 || sumComplete != vec.Expected.Complete || sumStatus != vec.Expected.Status {
				t.Fatalf("summary = (%.12f, %v, %q), want (%.12f, %v, %q)", sumCost, sumComplete, sumStatus, vec.Expected.Cost, vec.Expected.Complete, vec.Expected.Status)
			}
		})
	}
}

func TestPricingBoundaryGuardsAndCacheSavingCompleteness(t *testing.T) {
	t.Run("cache net saving rejects incomplete uncached counterfactual when prompt is unconfigured", func(t *testing.T) {
		prices := map[string]model.ModelPrice{
			"cache-only": {
				Prompt:              0,
				PromptConfigured:    false,
				CacheRead:           1.0,
				CacheReadConfigured: true,
			},
		}
		tokens := ModelTokens{
			InputTokens:     1_000_000,
			CacheReadTokens: 1_000_000,
		}
		eval := EvaluateCostForModel("cache-only", tokens, prices)
		if !eval.Complete || math.Abs(eval.Cost-1.0) > 1e-9 {
			t.Fatalf("actual eval = %+v, want complete $1", eval)
		}
		saving, ok := CacheNetSavingForModelCandidatesWithServiceTierMatched([]string{"cache-only"}, "", tokens, prices)
		if ok || saving != 0 {
			t.Fatalf("CacheNetSaving = (%v, %v), want (0, false) when uncached prompt rate is missing", saving, ok)
		}
	})

	t.Run("dividing before multiplying avoids finite overflow on large prompt rates", func(t *testing.T) {
		prices := map[string]model.ModelPrice{
			"huge-rate": {
				Prompt:           1e308,
				PromptConfigured: true,
			},
		}
		eval := EvaluateCostForModel("huge-rate", ModelTokens{InputTokens: 2}, prices)
		if !eval.Complete || math.IsInf(eval.Cost, 0) || math.IsNaN(eval.Cost) {
			t.Fatalf("huge-rate eval = %+v, want finite complete cost", eval)
		}
		want := 2e302
		if math.Abs(eval.Cost-want)/want > 1e-12 {
			t.Fatalf("huge-rate cost = %g, want %g", eval.Cost, want)
		}
	})

	t.Run("NaN configured rate is rejected instead of propagating NaN", func(t *testing.T) {
		prices := map[string]model.ModelPrice{
			"nan-rate": {
				Prompt:           math.NaN(),
				PromptConfigured: true,
			},
		}
		eval := EvaluateCostForModel("nan-rate", ModelTokens{InputTokens: 1_000_000}, prices)
		if eval.Complete || eval.Status != CostStatusUnpriced || math.IsNaN(eval.Cost) || eval.Cost != 0 {
			t.Fatalf("nan-rate eval = %+v, want unpriced 0", eval)
		}
	})
}

func BenchmarkEvaluateCostSummaryForModelCandidatesWithServiceTier(b *testing.B) {
	prices := map[string]model.ModelPrice{
		"custom-model": {
			Prompt:               10,
			PromptConfigured:     true,
			Completion:           20,
			CompletionConfigured: true,
			Cache:                0,
			CacheReadConfigured:  false,
		},
	}
	candidates := []string{"custom-model", "custom-model"}
	tokens := ModelTokens{
		InputTokens:     1_000_000,
		CacheReadTokens: 500_000,
		OutputTokens:    200_000,
	}
	b.ReportAllocs()
	for b.Loop() {
		_, _, _ = EvaluateCostSummaryForModelCandidatesWithServiceTier(candidates, "", tokens, prices)
	}
}
