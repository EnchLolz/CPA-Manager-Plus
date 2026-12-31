package pricing

import (
	"math"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

func TestCacheNetSavingForModelCandidatesWithServiceTierMatched(t *testing.T) {
	prices := map[string]model.ModelPrice{
		"claude-sonnet-4-6": {
			Prompt:                  3.0,
			Completion:              15.0,
			CacheRead:               0.3,
			CacheReadConfigured:     true,
			CacheCreation:           3.75,
			CacheCreationConfigured: true,
			ContextTiers: []model.ModelPriceContextTier{
				{
					ThresholdTokens:         200_000,
					Prompt:                  6.0,
					PromptConfigured:        true,
					Completion:              22.5,
					CompletionConfigured:    true,
					CacheRead:               0.6,
					CacheReadConfigured:     true,
					CacheCreation:           7.5,
					CacheCreationConfigured: true,
				},
			},
		},
	}

	// Standard tier: 1M total input = 200k uncached + 600k cache_read + 200k cache_creation.
	// Counterfactual uncached input: 1M * $3 = $3.00.
	// Actual input: 0.2*$3 + 0.6*$0.3 + 0.2*$3.75 = $0.60 + $0.18 + $0.75 = $1.53.
	// Net saving = $3.00 - $1.53 = $1.47 (already deducts cache creation surcharge of $0.15).
	saving, matched := CacheNetSavingForModelCandidatesWithServiceTierMatched(
		[]string{"claude-sonnet-4-6"},
		"",
		ModelTokens{
			InputTokens:         1_000_000,
			OutputTokens:        100_000,
			CacheReadTokens:     600_000,
			CacheCreationTokens: 200_000,
		},
		prices,
	)
	if !matched {
		t.Fatalf("expected price match")
	}
	if math.Abs(saving-1.47) > 1e-6 {
		t.Fatalf("net saving = %.6f, want 1.47", saving)
	}

	// Write-heavy workload (cache_creation only, zero cache_read) produces negative net saving.
	negSaving, matched := CacheNetSavingForModelCandidatesWithServiceTierMatched(
		[]string{"claude-sonnet-4-6"},
		"",
		ModelTokens{
			InputTokens:         1_000_000,
			CacheCreationTokens: 1_000_000,
		},
		prices,
	)
	if !matched {
		t.Fatalf("expected price match for write-heavy case")
	}
	if math.Abs(negSaving-(-0.75)) > 1e-6 {
		t.Fatalf("write-heavy net saving = %.6f, want -0.75", negSaving)
	}

	// Long-context tier doubles both prompt and cache rates -> saving doubles to $2.94.
	longSaving, matched := CacheNetSavingForModelCandidatesWithServiceTierMatched(
		[]string{"claude-sonnet-4-6"},
		"",
		ModelTokens{
			PricingModel:           "claude-sonnet-4-6",
			ContextThresholdTokens: 200_000,
			InputTokens:            1_000_000,
			CacheReadTokens:        600_000,
			CacheCreationTokens:    200_000,
		},
		prices,
	)
	if !matched {
		t.Fatalf("expected price match for long-context tier")
	}
	if math.Abs(longSaving-2.94) > 1e-6 {
		t.Fatalf("long-context net saving = %.6f, want 2.94", longSaving)
	}

	// Unpriced model reports matched=false and 0 saving.
	unpricedSaving, matched := CacheNetSavingForModelCandidatesWithServiceTierMatched(
		[]string{"unknown-custom-model"},
		"",
		ModelTokens{InputTokens: 1_000_000, CacheReadTokens: 800_000},
		prices,
	)
	if matched || unpricedSaving != 0 {
		t.Fatalf("unpriced = (%.6f, %v), want (0, false)", unpricedSaving, matched)
	}
}
