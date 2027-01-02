// Package pricing converts token aggregates into monetary cost given a model price book.
package pricing

import (
	"math"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

// PerMillion divides by one million to convert token-priced units (per 1M tokens).
const PerMillion = 1_000_000.0

// CostStatus classifies the valuation quality independently from the numeric dollar amount.
type CostStatus string

const (
	CostStatusComplete          CostStatus = "complete"
	CostStatusConfiguredZero    CostStatus = "configured_zero"
	CostStatusEstimatedFallback CostStatus = "estimated_fallback"
	CostStatusPartial           CostStatus = "partial"
	CostStatusUnpriced          CostStatus = "unpriced"
)

const (
	FallbackReasonCacheReadLegacyCache            = "cache_read_legacy_cache_fallback"
	FallbackReasonCacheReadPromptRatio            = "cache_read_prompt_ratio_fallback"
	FallbackReasonCacheCreationPrompt             = "cache_creation_prompt_fallback"
	FallbackReasonGPT56Official                   = "gpt56_official_fallback"
	FallbackReasonGPT56CacheReadPromptRatio       = "gpt56_cache_read_prompt_ratio_fallback"
	FallbackReasonGPT56CacheCreationPromptRatio   = "gpt56_cache_creation_prompt_ratio_fallback"
)

const (
	MissingComponentModel         = "model"
	MissingComponentPrompt        = "prompt"
	MissingComponentCompletion    = "completion"
	MissingComponentCache         = "cache"
	MissingComponentCacheRead     = "cache_read"
	MissingComponentCacheCreation = "cache_creation"
)

// CostEvaluation carries the computed dollar amount together with match,
// completeness, fallback basis, and missing rate component details.
type CostEvaluation struct {
	Cost              float64    `json:"cost"`
	Matched           bool       `json:"matched"`
	Complete          bool       `json:"complete"`
	Status            CostStatus `json:"status"`
	FallbackReasons   []string   `json:"fallbackReasons,omitempty"`
	MissingComponents []string   `json:"missingComponents,omitempty"`
}

const (
	fallbackMaskCacheReadLegacy uint8 = 1 << iota
	fallbackMaskCacheReadPromptRatio
	fallbackMaskCacheCreationPrompt
	fallbackMaskGPT56Official
	fallbackMaskGPT56CacheReadRatio
	fallbackMaskGPT56CacheCreationRatio
)

const (
	missingMaskPrompt uint8 = 1 << iota
	missingMaskCompletion
	missingMaskCache
	missingMaskCacheRead
	missingMaskCacheCreation
)

type segmentRates struct {
	prompt              float64
	completion          float64
	cache               float64
	cacheRead           float64
	cacheCreation       float64
	hasPrompt           bool
	hasCompletion       bool
	hasCache            bool
	hasCacheRead        bool
	hasCacheCreation    bool
	promptFallback      uint8
	completionFallback  uint8
	cacheFallback       uint8
	cacheReadFallback   uint8
	cacheCreateFallback uint8
}

type segmentEvalAcc struct {
	cost         float64
	consumed     int
	covered      int
	anyRate      bool
	fallbackMask uint8
	missingMask  uint8
}

func (a *segmentEvalAcc) merge(other segmentEvalAcc) {
	a.cost += other.cost
	a.consumed += other.consumed
	a.covered += other.covered
	a.anyRate = a.anyRate || other.anyRate
	a.fallbackMask |= other.fallbackMask
	a.missingMask |= other.missingMask
}

// ModelTokens represents the token totals consumed by a single model.
// CachedTokens is the remaining legacy/OpenAI-style cached input after any
// fine-grained cache_read/cache_creation values have already been removed.
type ModelTokens struct {
	PricingModel            string
	ContextThresholdTokens  int64
	InputTokens             int64
	OutputTokens            int64
	ReasoningTokens         int64
	CachedTokens            int64
	CacheReadTokens         int64
	CacheCreationTokens     int64
	LongInputTokens         int64
	LongOutputTokens        int64
	LongCachedTokens        int64
	LongCacheReadTokens     int64
	LongCacheCreationTokens int64
}

// CostForModel computes the dollar cost for a single (model, tokens) pair.
// InputTokens is the normalized total input, including cache buckets when the
// upstream protocol reports them separately. Fine-grained cache read/create
// dimensions are removed from prompt input and priced separately.
// Any residual CachedTokens are still charged at the legacy cache price; callers
// must pass the compatibility cached value, not CPA's Claude mirror copy.
// Older payloads keep the OpenAI-style cached-in-input behavior.
func CostForModel(modelName string, tokens ModelTokens, prices map[string]model.ModelPrice) float64 {
	price, usedOfficialFallback, ok := resolveModelPrice(modelName, prices)
	if !ok {
		return 0
	}
	return evaluatePriceWithLegacyLongContext(modelName, tokens, price, true, usedOfficialFallback).cost
}

func EvaluateCostForModel(modelName string, tokens ModelTokens, prices map[string]model.ModelPrice) CostEvaluation {
	return EvaluateCostForModelWithServiceTier(modelName, "", tokens, prices)
}

func EvaluateCostForModelWithServiceTier(modelName string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) CostEvaluation {
	return EvaluateCostForModelCandidatesWithServiceTier([]string{modelName}, serviceTier, tokens, prices)
}

func costForPrice(modelName string, tokens ModelTokens, price model.ModelPrice) float64 {
	return evaluatePriceWithLegacyLongContext(modelName, tokens, price, true, false).cost
}

func evaluatePriceWithLegacyLongContext(
	modelName string,
	tokens ModelTokens,
	price model.ModelPrice,
	allowLegacyLongContext bool,
	usedOfficialFallback bool,
) segmentEvalAcc {
	billableReasoningTokens := int64(0)
	if isGeminiModel(modelName) {
		billableReasoningTokens = maxInt64(tokens.ReasoningTokens, 0)
	}
	if effectivePrice, ok := activeContextPrice(tokens, price); ok {
		return evaluateSegment(
			modelName,
			maxInt64(tokens.InputTokens, 0),
			maxInt64(tokens.OutputTokens, 0),
			billableReasoningTokens,
			maxInt64(tokens.CachedTokens, 0),
			maxInt64(tokens.CacheReadTokens, 0),
			maxInt64(tokens.CacheCreationTokens, 0),
			effectivePrice,
			1,
			1,
			usedOfficialFallback,
		)
	}
	if allowLegacyLongContext && supportsLongContextPremium(modelName) {
		return evaluateLongContextModel(modelName, tokens, price, usedOfficialFallback)
	}
	return evaluateSegment(
		modelName,
		maxInt64(tokens.InputTokens, 0),
		maxInt64(tokens.OutputTokens, 0),
		billableReasoningTokens,
		maxInt64(tokens.CachedTokens, 0),
		maxInt64(tokens.CacheReadTokens, 0),
		maxInt64(tokens.CacheCreationTokens, 0),
		price,
		1,
		1,
		usedOfficialFallback,
	)
}

func evaluateLongContextModel(
	modelName string,
	tokens ModelTokens,
	price model.ModelPrice,
	usedOfficialFallback bool,
) segmentEvalAcc {
	inputTokens := maxInt64(tokens.InputTokens, 0)
	outputTokens := maxInt64(tokens.OutputTokens, 0)
	cachedTokens := maxInt64(tokens.CachedTokens, 0)
	cacheReadTokens := maxInt64(tokens.CacheReadTokens, 0)
	cacheCreationTokens := maxInt64(tokens.CacheCreationTokens, 0)

	longInputTokens := clampTokens(tokens.LongInputTokens, inputTokens)
	longOutputTokens := clampTokens(tokens.LongOutputTokens, outputTokens)
	longCachedTokens := clampTokens(tokens.LongCachedTokens, cachedTokens)
	longCacheReadTokens := clampTokens(tokens.LongCacheReadTokens, cacheReadTokens)
	longCacheCreationTokens := clampTokens(tokens.LongCacheCreationTokens, cacheCreationTokens)

	acc := evaluateSegment(
		modelName,
		inputTokens-longInputTokens,
		outputTokens-longOutputTokens,
		0,
		cachedTokens-longCachedTokens,
		cacheReadTokens-longCacheReadTokens,
		cacheCreationTokens-longCacheCreationTokens,
		price,
		1,
		1,
		usedOfficialFallback,
	)
	acc.merge(evaluateSegment(
		modelName,
		longInputTokens,
		longOutputTokens,
		0,
		longCachedTokens,
		longCacheReadTokens,
		longCacheCreationTokens,
		price,
		2,
		1.5,
		usedOfficialFallback,
	))
	return acc
}

func resolveSegmentRates(modelName string, price model.ModelPrice, usedOfficialFallback bool) segmentRates {
	gpt56 := isGPT56Model(modelName)
	officialFallback, hasOfficialFallback := officialGPT56Price(modelName)

	rates := segmentRates{}
	if configuredPriceValue(price.Prompt, price.PromptConfigured) {
		rates.prompt = price.Prompt
		rates.hasPrompt = true
		if usedOfficialFallback {
			rates.promptFallback = fallbackMaskGPT56Official
		}
	} else if gpt56 && hasOfficialFallback {
		rates.prompt = officialFallback.Prompt
		rates.hasPrompt = true
		rates.promptFallback = fallbackMaskGPT56Official
	}

	if configuredPriceValue(price.Completion, price.CompletionConfigured) {
		rates.completion = price.Completion
		rates.hasCompletion = true
		if usedOfficialFallback {
			rates.completionFallback = fallbackMaskGPT56Official
		}
	} else if gpt56 && hasOfficialFallback {
		rates.completion = officialFallback.Completion
		rates.hasCompletion = true
		rates.completionFallback = fallbackMaskGPT56Official
	}

	if configuredPriceValue(price.Cache, price.CacheConfigured) {
		rates.cache = price.Cache
		rates.hasCache = true
		if usedOfficialFallback {
			rates.cacheFallback = fallbackMaskGPT56Official
		}
	} else if usedOfficialFallback && hasOfficialFallback {
		rates.cache = officialFallback.Cache
		rates.hasCache = true
		rates.cacheFallback = fallbackMaskGPT56Official
	}

	if configuredPriceValue(price.CacheRead, price.CacheReadConfigured) {
		rates.cacheRead = price.CacheRead
		rates.hasCacheRead = true
		if usedOfficialFallback {
			rates.cacheReadFallback = fallbackMaskGPT56Official
		}
	} else if gpt56 && hasOfficialFallback {
		if rates.hasPrompt {
			rates.cacheRead = rates.prompt * 0.1
			rates.hasCacheRead = true
			rates.cacheReadFallback = fallbackMaskGPT56CacheReadRatio | rates.promptFallback
		}
	} else if rates.hasCache {
		rates.cacheRead = rates.cache
		rates.hasCacheRead = true
		rates.cacheReadFallback = fallbackMaskCacheReadLegacy | rates.cacheFallback
	} else if rates.hasPrompt {
		rates.cacheRead = rates.prompt * 0.1
		rates.hasCacheRead = true
		rates.cacheReadFallback = fallbackMaskCacheReadPromptRatio | rates.promptFallback
	}

	if configuredPriceValue(price.CacheCreation, price.CacheCreationConfigured) {
		rates.cacheCreation = price.CacheCreation
		rates.hasCacheCreation = true
		if usedOfficialFallback {
			rates.cacheCreateFallback = fallbackMaskGPT56Official
		}
	} else if gpt56 && hasOfficialFallback {
		if rates.hasPrompt {
			rates.cacheCreation = rates.prompt * 1.25
			rates.hasCacheCreation = true
			rates.cacheCreateFallback = fallbackMaskGPT56CacheCreationRatio | rates.promptFallback
		}
	} else if rates.hasPrompt {
		rates.cacheCreation = rates.prompt
		rates.hasCacheCreation = true
		rates.cacheCreateFallback = fallbackMaskCacheCreationPrompt | rates.promptFallback
	}

	return rates
}

func evaluateSegment(
	modelName string,
	inputTokens int64,
	outputTokens int64,
	reasoningTokens int64,
	cachedTokens int64,
	cacheReadTokens int64,
	cacheCreationTokens int64,
	price model.ModelPrice,
	inputMultiplier float64,
	outputMultiplier float64,
	usedOfficialFallback bool,
) segmentEvalAcc {
	rates := resolveSegmentRates(modelName, price, usedOfficialFallback)
	readTokens := cachedTokens + cacheReadTokens
	promptTokens := maxInt64(inputTokens-readTokens-cacheCreationTokens, 0)
	billableOutputTokens := outputTokens + reasoningTokens

	acc := segmentEvalAcc{
		anyRate: rates.hasPrompt || rates.hasCompletion || rates.hasCache || rates.hasCacheRead || rates.hasCacheCreation,
	}
	if promptTokens > 0 {
		acc.consumed++
		if rates.hasPrompt {
			acc.covered++
			acc.cost += (float64(promptTokens) / PerMillion) * rates.prompt * inputMultiplier
			acc.fallbackMask |= rates.promptFallback
		} else {
			acc.missingMask |= missingMaskPrompt
		}
	}
	if cachedTokens > 0 {
		acc.consumed++
		if rates.hasCache {
			acc.covered++
			acc.cost += (float64(cachedTokens) / PerMillion) * rates.cache * inputMultiplier
			acc.fallbackMask |= rates.cacheFallback
		} else {
			acc.missingMask |= missingMaskCache
		}
	}
	if cacheReadTokens > 0 {
		acc.consumed++
		if rates.hasCacheRead {
			acc.covered++
			acc.cost += (float64(cacheReadTokens) / PerMillion) * rates.cacheRead * inputMultiplier
			acc.fallbackMask |= rates.cacheReadFallback
		} else {
			acc.missingMask |= missingMaskCacheRead
		}
	}
	if cacheCreationTokens > 0 {
		acc.consumed++
		if rates.hasCacheCreation {
			acc.covered++
			acc.cost += (float64(cacheCreationTokens) / PerMillion) * rates.cacheCreation * inputMultiplier
			acc.fallbackMask |= rates.cacheCreateFallback
		} else {
			acc.missingMask |= missingMaskCacheCreation
		}
	}
	if billableOutputTokens > 0 {
		acc.consumed++
		if rates.hasCompletion {
			acc.covered++
			acc.cost += (float64(billableOutputTokens) / PerMillion) * rates.completion * outputMultiplier
			acc.fallbackMask |= rates.completionFallback
		} else {
			acc.missingMask |= missingMaskCompletion
		}
	}
	return acc
}

func decodeFallbackReasons(mask uint8) []string {
	if mask == 0 {
		return nil
	}
	reasons := make([]string, 0, 4)
	if mask&fallbackMaskCacheReadLegacy != 0 {
		reasons = append(reasons, FallbackReasonCacheReadLegacyCache)
	}
	if mask&fallbackMaskCacheReadPromptRatio != 0 {
		reasons = append(reasons, FallbackReasonCacheReadPromptRatio)
	}
	if mask&fallbackMaskCacheCreationPrompt != 0 {
		reasons = append(reasons, FallbackReasonCacheCreationPrompt)
	}
	if mask&fallbackMaskGPT56Official != 0 {
		reasons = append(reasons, FallbackReasonGPT56Official)
	}
	if mask&fallbackMaskGPT56CacheReadRatio != 0 {
		reasons = append(reasons, FallbackReasonGPT56CacheReadPromptRatio)
	}
	if mask&fallbackMaskGPT56CacheCreationRatio != 0 {
		reasons = append(reasons, FallbackReasonGPT56CacheCreationPromptRatio)
	}
	return reasons
}

func decodeMissingComponents(mask uint8) []string {
	if mask == 0 {
		return nil
	}
	missing := make([]string, 0, 5)
	if mask&missingMaskPrompt != 0 {
		missing = append(missing, MissingComponentPrompt)
	}
	if mask&missingMaskCompletion != 0 {
		missing = append(missing, MissingComponentCompletion)
	}
	if mask&missingMaskCache != 0 {
		missing = append(missing, MissingComponentCache)
	}
	if mask&missingMaskCacheRead != 0 {
		missing = append(missing, MissingComponentCacheRead)
	}
	if mask&missingMaskCacheCreation != 0 {
		missing = append(missing, MissingComponentCacheCreation)
	}
	return missing
}

func sanitizeComputedCost(cost float64) (float64, bool) {
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return 0, false
	}
	return cost, true
}

func summarizeEvaluation(acc segmentEvalAcc) (cost float64, complete bool, status CostStatus) {
	safeCost, ok := sanitizeComputedCost(acc.cost)
	if !ok {
		return 0, false, CostStatusUnpriced
	}
	if acc.consumed == 0 {
		if acc.anyRate {
			return 0, true, CostStatusComplete
		}
		return 0, false, CostStatusUnpriced
	}
	if acc.covered == 0 {
		return 0, false, CostStatusUnpriced
	}
	if acc.covered < acc.consumed {
		return safeCost, false, CostStatusPartial
	}
	if acc.fallbackMask != 0 {
		return safeCost, true, CostStatusEstimatedFallback
	}
	if safeCost == 0 {
		return 0, true, CostStatusConfiguredZero
	}
	return safeCost, true, CostStatusComplete
}

func finalizeCostEvaluation(acc segmentEvalAcc) CostEvaluation {
	cost, complete, status := summarizeEvaluation(acc)
	return CostEvaluation{
		Cost:              cost,
		Matched:           true,
		Complete:          complete,
		Status:            status,
		FallbackReasons:   decodeFallbackReasons(acc.fallbackMask),
		MissingComponents: decodeMissingComponents(acc.missingMask),
	}
}

// ServiceTierMultiplier returns the OpenAI Priority processing multiplier for
// the actual usage service tier. This compatibility layer keeps today's tier
// multiplier rules centralized; a future price model should store explicit
// per-tier prices such as standard, priority, flex, and batch.
func ServiceTierMultiplier(modelName string, serviceTier string) float64 {
	tier := strings.ToLower(strings.TrimSpace(serviceTier))
	if tier == "flex" || tier == "batch" {
		return 0.5
	}
	if tier != "priority" && tier != "fast" {
		return 1
	}

	modelName = strings.ToLower(strings.TrimSpace(modelName))
	switch {
	case isModelFamily(modelName, "gpt-5.6"):
		return 2
	case isModelFamily(modelName, "gpt-5.5"):
		return 2.5
	case isModelFamily(modelName, "gpt-5.4-mini"):
		return 2
	case isModelFamily(modelName, "gpt-5.4"):
		return 2
	case isModelFamily(modelName, "gpt-5.3-codex"):
		return 2
	default:
		return 1
	}
}

// CostForModelWithServiceTier selects context or explicit service-tier prices
// before falling back to the compatibility multiplier for older price books.
func CostForModelWithServiceTier(modelName string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) float64 {
	price, usedOfficialFallback, ok := resolveModelPrice(modelName, prices)
	if !ok {
		return 0
	}
	return evaluatePriceWithServiceTier(modelName, serviceTier, tokens, price, usedOfficialFallback).cost
}

// CostForModelCandidatesWithServiceTier uses the first candidate to determine
// model-specific billing behavior and the first priced candidate for rates.
// Callers should pass resolved/upstream model first, followed by the requested
// display model or alias as a price fallback.
func CostForModelCandidatesWithServiceTier(modelNames []string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) float64 {
	cost, _ := CostForModelCandidatesWithServiceTierMatched(modelNames, serviceTier, tokens, prices)
	return cost
}

// resolveCandidatePrice picks the behavior model (first non-empty candidate)
// and the first matching rate entry across explicit PricingModel, candidates,
// and built-in GPT-5.6 fallbacks.
func resolveCandidatePrice(modelNames []string, tokens ModelTokens, prices map[string]model.ModelPrice) (string, model.ModelPrice, bool, bool) {
	behaviorModel := ""
	for _, raw := range modelNames {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			behaviorModel = trimmed
			break
		}
	}
	if pricingModel := strings.TrimSpace(tokens.PricingModel); pricingModel != "" {
		if price, ok := prices[pricingModel]; ok {
			return behaviorModel, price, false, true
		}
	}
	for _, raw := range modelNames {
		modelName := strings.TrimSpace(raw)
		if modelName == "" {
			continue
		}
		if price, ok := prices[modelName]; ok {
			return behaviorModel, price, false, true
		}
	}
	for _, raw := range modelNames {
		modelName := strings.TrimSpace(raw)
		if modelName == "" {
			continue
		}
		if price, ok := officialGPT56Price(modelName); ok {
			return behaviorModel, price, true, true
		}
	}
	return behaviorModel, model.ModelPrice{}, false, false
}

// EvaluateCostSummaryForModelCandidatesWithServiceTier computes cost,
// completeness, and status without allocating diagnostic slices.
func EvaluateCostSummaryForModelCandidatesWithServiceTier(modelNames []string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) (cost float64, complete bool, status CostStatus) {
	behaviorModel, price, usedOfficialFallback, ok := resolveCandidatePrice(modelNames, tokens, prices)
	if !ok {
		return 0, false, CostStatusUnpriced
	}
	acc := evaluatePriceWithServiceTier(behaviorModel, serviceTier, tokens, price, usedOfficialFallback)
	return summarizeEvaluation(acc)
}

// EvaluateCostForModelCandidatesWithServiceTier computes cost and valuation
// status across explicit rates, compatibility fallbacks, partial coverage, and
// missing prices.
func EvaluateCostForModelCandidatesWithServiceTier(modelNames []string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) CostEvaluation {
	behaviorModel, price, usedOfficialFallback, ok := resolveCandidatePrice(modelNames, tokens, prices)
	if !ok {
		return CostEvaluation{
			Cost:              0,
			Matched:           false,
			Complete:          false,
			Status:            CostStatusUnpriced,
			MissingComponents: []string{MissingComponentModel},
		}
	}
	acc := evaluatePriceWithServiceTier(behaviorModel, serviceTier, tokens, price, usedOfficialFallback)
	return finalizeCostEvaluation(acc)
}

// CostForModelCandidatesWithServiceTierMatched computes the cost like
// CostForModelCandidatesWithServiceTier and reports whether any candidate or
// built-in model price matched.
func CostForModelCandidatesWithServiceTierMatched(modelNames []string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) (float64, bool) {
	behaviorModel, price, usedOfficialFallback, ok := resolveCandidatePrice(modelNames, tokens, prices)
	if !ok {
		return 0, false
	}
	acc := evaluatePriceWithServiceTier(behaviorModel, serviceTier, tokens, price, usedOfficialFallback)
	safeCost, _ := sanitizeComputedCost(acc.cost)
	return safeCost, true
}

// CacheNetSavingForModelCandidatesWithServiceTierMatched estimates the net dollar
// delta between a counterfactual uncached execution (all cache-read and
// cache-creation tokens billed at standard input prompt rates under the same
// context band and service tier) and the actual billed cost. Positive values
// indicate net savings after deducting any cache-creation premium; negative
// values indicate that cache write surcharges exceeded cache read discounts.
// Returns (0, false) whenever either the actual or uncached counterfactual
// valuation lacks required rate coverage.
func CacheNetSavingForModelCandidatesWithServiceTierMatched(modelNames []string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) (float64, bool) {
	if tokens.InputTokens < 0 || tokens.OutputTokens < 0 || tokens.ReasoningTokens < 0 ||
		tokens.CachedTokens < 0 || tokens.CacheReadTokens < 0 || tokens.CacheCreationTokens < 0 ||
		tokens.LongInputTokens < 0 || tokens.LongOutputTokens < 0 || tokens.LongCachedTokens < 0 ||
		tokens.LongCacheReadTokens < 0 || tokens.LongCacheCreationTokens < 0 {
		return 0, false
	}
	behaviorModel, price, usedOfficialFallback, ok := resolveCandidatePrice(modelNames, tokens, prices)
	if !ok {
		return 0, false
	}
	cached := tokens.CachedTokens
	cacheRead := tokens.CacheReadTokens
	cacheCreation := tokens.CacheCreationTokens
	if cached == 0 && cacheRead == 0 && cacheCreation == 0 {
		_, complete, _ := summarizeEvaluation(evaluatePriceWithServiceTier(behaviorModel, serviceTier, tokens, price, usedOfficialFallback))
		if !complete {
			return 0, false
		}
		return 0, true
	}

	actualAcc := evaluatePriceWithServiceTier(behaviorModel, serviceTier, tokens, price, usedOfficialFallback)
	actualCost, actualComplete, _ := summarizeEvaluation(actualAcc)
	if !actualComplete {
		return 0, false
	}

	noCacheTokens := tokens
	noCacheTokens.InputTokens = maxInt64(tokens.InputTokens, cached+cacheRead+cacheCreation)
	noCacheTokens.CachedTokens = 0
	noCacheTokens.CacheReadTokens = 0
	noCacheTokens.CacheCreationTokens = 0

	longCacheTotal := tokens.LongCachedTokens + tokens.LongCacheReadTokens + tokens.LongCacheCreationTokens
	noCacheTokens.LongInputTokens = maxInt64(tokens.LongInputTokens, longCacheTotal)
	noCacheTokens.LongCachedTokens = 0
	noCacheTokens.LongCacheReadTokens = 0
	noCacheTokens.LongCacheCreationTokens = 0

	noCacheAcc := evaluatePriceWithServiceTier(behaviorModel, serviceTier, noCacheTokens, price, usedOfficialFallback)
	noCacheCost, noCacheComplete, _ := summarizeEvaluation(noCacheAcc)
	if !noCacheComplete {
		return 0, false
	}
	delta := noCacheCost - actualCost
	if math.IsNaN(delta) || math.IsInf(delta, 0) {
		return 0, false
	}
	return delta, true
}

// CacheNetSavingForModelWithServiceTier computes CacheNetSavingForModelCandidatesWithServiceTierMatched
// for a single model name.
func CacheNetSavingForModelWithServiceTier(modelName string, serviceTier string, tokens ModelTokens, prices map[string]model.ModelPrice) float64 {
	saving, _ := CacheNetSavingForModelCandidatesWithServiceTierMatched([]string{modelName}, serviceTier, tokens, prices)
	return saving
}

// SumCost folds CostForModel over a slice of (model, tokens) tuples.
type Item struct {
	Model  string
	Tokens ModelTokens
}

// SumCost adds up the cost across multiple items.
func SumCost(items []Item, prices map[string]model.ModelPrice) float64 {
	total := 0.0
	for _, item := range items {
		total += CostForModel(item.Model, item.Tokens, prices)
	}
	return total
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

func isModelFamily(modelName string, family string) bool {
	modelName = normalizedModelSlug(modelName)
	return modelName == family || strings.HasPrefix(modelName, family+"-")
}

func isGPT56Model(modelName string) bool {
	return isModelFamily(modelName, "gpt-5.6")
}

func isGeminiModel(modelName string) bool {
	slug := normalizedModelSlug(modelName)
	return strings.HasPrefix(slug, "gemini") || strings.Contains(slug, "gemini-")
}

func supportsLongContextPremium(modelName string) bool {
	slug := normalizedModelSlug(modelName)
	if isGPT56Model(slug) {
		return true
	}
	if slug == "gpt-5.5" || strings.HasPrefix(slug, "gpt-5.5-20") {
		return true
	}
	return slug == "gpt-5.4" || strings.HasPrefix(slug, "gpt-5.4-20") ||
		slug == "gpt-5.4-pro" || strings.HasPrefix(slug, "gpt-5.4-pro-20")
}

func evaluatePriceWithServiceTier(
	modelName, serviceTier string,
	tokens ModelTokens,
	price model.ModelPrice,
	usedOfficialFallback bool,
) segmentEvalAcc {
	if activeContextTier(tokens, price) {
		return evaluatePriceWithLegacyLongContext(modelName, tokens, price, true, usedOfficialFallback)
	}
	legacyLongContext := len(price.ContextTiers) == 0 && supportsLongContextPremium(modelName) && tokens.LongInputTokens > 0
	if legacyLongContext {
		tier := strings.ToLower(strings.TrimSpace(serviceTier))
		if tier != "priority" && tier != "fast" {
			if effectivePrice, ok := model.ModelPriceForServiceTier(price, serviceTier); ok {
				return evaluatePriceWithLegacyLongContext(modelName, tokens, effectivePrice, true, usedOfficialFallback)
			}
			acc := evaluatePriceWithLegacyLongContext(modelName, tokens, price, true, usedOfficialFallback)
			acc.cost *= ServiceTierMultiplier(modelName, serviceTier)
			return acc
		}
		shortTokens, longTokens := splitLegacyLongContextTokens(tokens)
		longAcc := evaluatePriceWithLegacyLongContext(modelName, longTokens, price, true, usedOfficialFallback)
		var shortAcc segmentEvalAcc
		if effectivePrice, ok := model.ModelPriceForServiceTier(price, serviceTier); ok {
			shortAcc = evaluatePriceWithLegacyLongContext(modelName, shortTokens, effectivePrice, false, usedOfficialFallback)
		} else {
			shortAcc = evaluatePriceWithLegacyLongContext(modelName, shortTokens, price, false, usedOfficialFallback)
			shortAcc.cost *= ServiceTierMultiplier(modelName, serviceTier)
		}
		shortAcc.merge(longAcc)
		return shortAcc
	}
	if effectivePrice, ok := model.ModelPriceForServiceTier(price, serviceTier); ok {
		return evaluatePriceWithLegacyLongContext(modelName, tokens, effectivePrice, len(price.ContextTiers) == 0, usedOfficialFallback)
	}
	acc := evaluatePriceWithLegacyLongContext(modelName, tokens, price, true, usedOfficialFallback)
	acc.cost *= ServiceTierMultiplier(modelName, serviceTier)
	return acc
}

func splitLegacyLongContextTokens(tokens ModelTokens) (ModelTokens, ModelTokens) {
	longTokens := ModelTokens{
		PricingModel:        tokens.PricingModel,
		InputTokens:         clampTokens(tokens.LongInputTokens, maxInt64(tokens.InputTokens, 0)),
		OutputTokens:        clampTokens(tokens.LongOutputTokens, maxInt64(tokens.OutputTokens, 0)),
		CachedTokens:        clampTokens(tokens.LongCachedTokens, maxInt64(tokens.CachedTokens, 0)),
		CacheReadTokens:     clampTokens(tokens.LongCacheReadTokens, maxInt64(tokens.CacheReadTokens, 0)),
		CacheCreationTokens: clampTokens(tokens.LongCacheCreationTokens, maxInt64(tokens.CacheCreationTokens, 0)),
	}
	longTokens.LongInputTokens = longTokens.InputTokens
	longTokens.LongOutputTokens = longTokens.OutputTokens
	longTokens.LongCachedTokens = longTokens.CachedTokens
	longTokens.LongCacheReadTokens = longTokens.CacheReadTokens
	longTokens.LongCacheCreationTokens = longTokens.CacheCreationTokens

	shortTokens := ModelTokens{
		PricingModel:        tokens.PricingModel,
		InputTokens:         maxInt64(tokens.InputTokens, 0) - longTokens.InputTokens,
		OutputTokens:        maxInt64(tokens.OutputTokens, 0) - longTokens.OutputTokens,
		CachedTokens:        maxInt64(tokens.CachedTokens, 0) - longTokens.CachedTokens,
		CacheReadTokens:     maxInt64(tokens.CacheReadTokens, 0) - longTokens.CacheReadTokens,
		CacheCreationTokens: maxInt64(tokens.CacheCreationTokens, 0) - longTokens.CacheCreationTokens,
	}
	return shortTokens, longTokens
}

func activeContextTier(tokens ModelTokens, price model.ModelPrice) bool {
	if tokens.ContextThresholdTokens <= 0 {
		return false
	}
	_, ok := model.ModelPriceForContextThreshold(price, tokens.ContextThresholdTokens)
	return ok
}

func activeContextPrice(tokens ModelTokens, price model.ModelPrice) (model.ModelPrice, bool) {
	if len(price.ContextTiers) == 0 || tokens.ContextThresholdTokens == 0 {
		return model.ModelPrice{}, false
	}
	effective, ok := model.ModelPriceForContextThreshold(price, tokens.ContextThresholdTokens)
	return effective, ok
}

func resolveModelPrice(modelName string, prices map[string]model.ModelPrice) (model.ModelPrice, bool, bool) {
	if price, ok := prices[modelName]; ok {
		return price, false, true
	}
	price, ok := officialGPT56Price(modelName)
	return price, ok, ok
}

func officialGPT56Price(modelName string) (model.ModelPrice, bool) {
	slug := normalizedModelSlug(modelName)
	switch {
	case isModelFamily(slug, "gpt-5.6-sol"):
		return model.ModelPrice{
			Prompt: 5, Completion: 30, Cache: 0.5, CacheRead: 0.5, CacheCreation: 6.25,
			PromptConfigured: true, CompletionConfigured: true, CacheReadConfigured: true, CacheCreationConfigured: true,
		}, true
	case isModelFamily(slug, "gpt-5.6-terra"):
		return model.ModelPrice{
			Prompt: 2.5, Completion: 15, Cache: 0.25, CacheRead: 0.25, CacheCreation: 3.125,
			PromptConfigured: true, CompletionConfigured: true, CacheReadConfigured: true, CacheCreationConfigured: true,
		}, true
	case isModelFamily(slug, "gpt-5.6-luna"):
		return model.ModelPrice{
			Prompt: 1, Completion: 6, Cache: 0.1, CacheRead: 0.1, CacheCreation: 1.25,
			PromptConfigured: true, CompletionConfigured: true, CacheReadConfigured: true, CacheCreationConfigured: true,
		}, true
	default:
		return model.ModelPrice{}, false
	}
}

func normalizedModelSlug(modelName string) string {
	modelName = strings.ToLower(strings.TrimSpace(modelName))
	if index := strings.LastIndex(modelName, "/"); index >= 0 {
		modelName = modelName[index+1:]
	}
	return modelName
}

func clampTokens(value int64, total int64) int64 {
	if value <= 0 || total <= 0 {
		return 0
	}
	if value > total {
		return total
	}
	return value
}

func configuredPriceValue(value float64, configured bool) bool {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return false
	}
	return configured || value > 0
}
