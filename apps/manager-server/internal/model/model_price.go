package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

const (
	ModelPriceAssociationAuto   = "auto"
	ModelPriceAssociationPinned = "pinned"
	ModelPriceAssociationManual = "manual"
)

type ModelPrice struct {
	Prompt                  float64                 `json:"prompt"`
	Completion              float64                 `json:"completion"`
	Cache                   float64                 `json:"cache"`
	CacheRead               float64                 `json:"cacheRead,omitempty"`
	CacheCreation           float64                 `json:"cacheCreation,omitempty"`
	PromptConfigured        bool                    `json:"promptConfigured,omitempty"`
	CompletionConfigured    bool                    `json:"completionConfigured,omitempty"`
	// CacheConfigured is populated only from persisted context/service tier overlays;
	// base model_prices rows do not persist an independent cache_configured column.
	CacheConfigured         bool                    `json:"-"`
	CacheReadConfigured     bool                    `json:"cacheReadConfigured,omitempty"`
	CacheCreationConfigured bool                    `json:"cacheCreationConfigured,omitempty"`
	Source                  string                  `json:"source,omitempty"`
	SourceModelID           string                  `json:"sourceModelId,omitempty"`
	AssociationMode         string                  `json:"associationMode,omitempty"`
	RawJSON                 string                  `json:"rawJson,omitempty"`
	ContextTiers            []ModelPriceContextTier `json:"contextTiers,omitempty"`
	ServiceTiers            []ModelPriceServiceTier `json:"serviceTiers,omitempty"`
	UpdatedAtMS             int64                   `json:"updatedAtMs,omitempty"`
	SyncedAtMS              *int64                  `json:"syncedAtMs,omitempty"`
}

func CanonicalizeModelPriceSource(source string) string {
	trimmed := strings.TrimSpace(source)
	switch strings.ToLower(trimmed) {
	case "models.dev":
		return "models.dev"
	case "litellm":
		return "litellm"
	case "openrouter":
		return "openrouter"
	case "sync":
		return "sync"
	case ModelPriceAssociationManual:
		return ModelPriceAssociationManual
	default:
		return trimmed
	}
}

func NormalizeModelPriceAssociationMode(source, sourceModelID, associationMode string) string {
	normalizedSource := strings.ToLower(strings.TrimSpace(source))
	normalizedSourceModelID := strings.TrimSpace(sourceModelID)
	normalizedMode := strings.ToLower(strings.TrimSpace(associationMode))
	switch normalizedMode {
	case ModelPriceAssociationManual:
		return ModelPriceAssociationManual
	case ModelPriceAssociationPinned:
		if normalizedSource == "models.dev" && normalizedSourceModelID != "" {
			return ModelPriceAssociationPinned
		}
		return ModelPriceAssociationAuto
	default:
		if normalizedSource == ModelPriceAssociationManual {
			return ModelPriceAssociationManual
		}
		return ModelPriceAssociationAuto
	}
}

type modelPriceRowWitnessPayload struct {
	Prompt                  float64                 `json:"prompt"`
	Completion              float64                 `json:"completion"`
	Cache                   float64                 `json:"cache"`
	CacheRead               float64                 `json:"cacheRead"`
	CacheCreation           float64                 `json:"cacheCreation"`
	PromptConfigured        bool                    `json:"promptConfigured"`
	CompletionConfigured    bool                    `json:"completionConfigured"`
	CacheReadConfigured     bool                    `json:"cacheReadConfigured"`
	CacheCreationConfigured bool                    `json:"cacheCreationConfigured"`
	Source                  string                  `json:"source"`
	SourceModelID           string                  `json:"sourceModelId"`
	AssociationMode         string                  `json:"associationMode"`
	ContextTiers            []ModelPriceContextTier `json:"contextTiers,omitempty"`
	ServiceTiers            []ModelPriceServiceTier `json:"serviceTiers,omitempty"`
	UpdatedAtMS             int64                   `json:"updatedAtMs"`
}

func ModelPriceRowWitness(price ModelPrice) string {
	source := CanonicalizeModelPriceSource(price.Source)
	sourceModelID := strings.TrimSpace(price.SourceModelID)
	mode := NormalizeModelPriceAssociationMode(source, sourceModelID, price.AssociationMode)
	contextTiers, _ := NormalizeModelPriceContextTiers(price.ContextTiers)
	serviceTiers, _ := NormalizeModelPriceServiceTiers(price.ServiceTiers)
	payload := modelPriceRowWitnessPayload{
		Prompt:                  price.Prompt,
		Completion:              price.Completion,
		Cache:                   price.Cache,
		CacheRead:               price.CacheRead,
		CacheCreation:           price.CacheCreation,
		PromptConfigured:        price.PromptConfigured,
		CompletionConfigured:    price.CompletionConfigured,
		CacheReadConfigured:     price.CacheReadConfigured,
		CacheCreationConfigured: price.CacheCreationConfigured,
		Source:                  source,
		SourceModelID:           sourceModelID,
		AssociationMode:         mode,
		ContextTiers:            contextTiers,
		ServiceTiers:            serviceTiers,
		UpdatedAtMS:             price.UpdatedAtMS,
	}
	encoded, _ := json.Marshal(payload)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

type modelPriceCatalogSnapshotPayload struct {
	Prompt                  float64                 `json:"prompt"`
	Completion              float64                 `json:"completion"`
	Cache                   float64                 `json:"cache"`
	CacheRead               float64                 `json:"cacheRead"`
	CacheCreation           float64                 `json:"cacheCreation"`
	PromptConfigured        bool                    `json:"promptConfigured"`
	CompletionConfigured    bool                    `json:"completionConfigured"`
	CacheReadConfigured     bool                    `json:"cacheReadConfigured"`
	CacheCreationConfigured bool                    `json:"cacheCreationConfigured"`
	Source                  string                  `json:"source"`
	SourceModelID           string                  `json:"sourceModelId"`
	ContextTiers            []ModelPriceContextTier `json:"contextTiers,omitempty"`
	ServiceTiers            []ModelPriceServiceTier `json:"serviceTiers,omitempty"`
}

func ModelPriceCatalogSnapshotDigest(price ModelPrice) string {
	source := CanonicalizeModelPriceSource(price.Source)
	sourceModelID := strings.TrimSpace(price.SourceModelID)
	contextTiers, _ := NormalizeModelPriceContextTiers(price.ContextTiers)
	serviceTiers, _ := NormalizeModelPriceServiceTiers(price.ServiceTiers)
	payload := modelPriceCatalogSnapshotPayload{
		Prompt:                  price.Prompt,
		Completion:              price.Completion,
		Cache:                   price.Cache,
		CacheRead:               price.CacheRead,
		CacheCreation:           price.CacheCreation,
		PromptConfigured:        price.PromptConfigured,
		CompletionConfigured:    price.CompletionConfigured,
		CacheReadConfigured:     price.CacheReadConfigured,
		CacheCreationConfigured: price.CacheCreationConfigured,
		Source:                  source,
		SourceModelID:           sourceModelID,
		ContextTiers:            contextTiers,
		ServiceTiers:            serviceTiers,
	}
	encoded, _ := json.Marshal(payload)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func ModelPriceTableRevision(prices map[string]ModelPrice) string {
	keys := make([]string, 0, len(prices))
	for modelID := range prices {
		keys = append(keys, modelID)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, modelID := range keys {
		_, _ = h.Write([]byte(modelID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ModelPriceRowWitness(prices[modelID])))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

type ModelPriceSyncResult struct {
	Imported  int      `json:"imported"`
	Skipped   int      `json:"skipped"`
	Preserved []string `json:"preserved,omitempty"`
}

type ModelUsageStat struct {
	Model          string `json:"model"`
	Calls          int64  `json:"calls"`
	RequestedCalls int64  `json:"requested_calls"`
	ResolvedCalls  int64  `json:"resolved_calls"`
}

type ModelUsageSummary struct {
	SampledEvents int64            `json:"sampled_events"`
	TotalEvents   int64            `json:"total_events"`
	Truncated     bool             `json:"truncated"`
	Models        []ModelUsageStat `json:"models"`
}
