package usage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

type Event struct {
	RequestID         string `json:"request_id,omitempty"`
	// ExecutionID is the per-attempt identifier emitted by CPA (execution_id).
	// It is used only when computing EventHash so concurrent attempts sharing
	// a request_id or millisecond timestamp do not collide; never exported.
	ExecutionID       string `json:"-"`
	EventHash         string `json:"event_hash"`
	TimestampMS       int64  `json:"timestamp_ms"`
	Timestamp         string `json:"timestamp"`
	Provider          string `json:"provider,omitempty"`
	ExecutorType      string `json:"executor_type,omitempty"`
	Model             string `json:"model"`
	AnalyticsModel    string `json:"analytics_model,omitempty"`
	RequestedModel    string `json:"requested_model,omitempty"`
	ResolvedModel     string `json:"resolved_model,omitempty"`
	ResponseModel     string `json:"response_model,omitempty"`
	SessionID         string `json:"session_id,omitempty"`
	ParentSessionID   string `json:"parent_session_id,omitempty"`
	AccessTokenSHA256 string `json:"access_token_sha256,omitempty"`
	Generate          *bool  `json:"generate,omitempty"`
	Stream            *bool  `json:"stream,omitempty"`
	Endpoint          string `json:"endpoint,omitempty"`
	Method            string `json:"method,omitempty"`
	Path              string `json:"path,omitempty"`
	// Downstream request metadata is available only to authenticated monitoring
	// APIs. Compatible usage payloads and JSONL exports intentionally omit it.
	ClientIP              string `json:"-"`
	XForwardedFor         string `json:"-"`
	UserAgent             string `json:"-"`
	AuthType              string `json:"auth_type,omitempty"`
	ClientCategory        string `json:"client_category,omitempty"`
	AuthIndex             string `json:"auth_index,omitempty"`
	Source                string `json:"source,omitempty"`
	SourceHash            string `json:"source_hash,omitempty"`
	APIKeyHash            string `json:"api_key_hash,omitempty"`
	AccountSnapshot       string `json:"account_snapshot,omitempty"`
	AuthLabelSnapshot     string `json:"auth_label_snapshot,omitempty"`
	AuthFileSnapshot      string `json:"auth_file_snapshot,omitempty"`
	AuthProviderSnapshot  string `json:"auth_provider_snapshot,omitempty"`
	AuthAccountIDSnapshot string `json:"auth_account_id_snapshot,omitempty"`
	AuthProjectIDSnapshot string `json:"auth_project_id_snapshot,omitempty"`
	AuthSnapshotAtMS      int64  `json:"auth_snapshot_at_ms,omitempty"`
	// ClaudeCredentialMismatch is transient collector evidence, never exported.
	ClaudeCredentialMismatch bool `json:"-"`
	// ClaudeSourceAccount preserves the unmasked normalized source identity
	// captured at ingest for Claude OAuth attribution; it is never exported or persisted.
	ClaudeSourceAccount string `json:"-"`
	// ReasoningEffort is the request-side effort setting added by CPA v7.1.18+.
	// It is not the same as response-side tokens.reasoning_tokens usage.
	ReasoningEffort     string `json:"reasoning_effort,omitempty"`
	ServiceTier         string `json:"service_tier,omitempty"`
	RequestServiceTier  string `json:"request_service_tier,omitempty"`
	ResponseServiceTier string `json:"response_service_tier,omitempty"`
	CacheInputMode      string `json:"cache_input_mode,omitempty"`
	InputTokens         int64  `json:"input_tokens"`
	OutputTokens        int64  `json:"output_tokens"`
	ReasoningTokens     int64  `json:"reasoning_tokens"`
	CachedTokens        int64  `json:"cached_tokens"`
	CacheTokens         int64  `json:"cache_tokens"`
	CacheReadTokens     int64  `json:"cache_read_tokens"`
	CacheCreationTokens int64  `json:"cache_creation_tokens"`
	// Normalized token buckets are persisted for aggregation and billing but are
	// not exposed in compatible usage payloads.
	NormalizedUncachedInputTokens int64 `json:"-"`
	NormalizedTotalInputTokens    int64 `json:"-"`
	NormalizedCacheReadTokens     int64 `json:"-"`
	NormalizedCacheCreationTokens int64 `json:"-"`
	TotalTokens                   int64 `json:"total_tokens"`
	// PreserveArchiveDerivedFields is set only after an internal archive record
	// passes schema validation. It keeps persisted accounting and service-tier
	// semantics stable when an archive is restored by a newer CPAMP version.
	PreserveArchiveDerivedFields bool   `json:"-"`
	LatencyMS                    *int64 `json:"latency_ms,omitempty"`
	TTFTMS                       *int64 `json:"ttft_ms,omitempty"`
	Failed                       bool   `json:"failed"`
	FailStatusCode               int    `json:"fail_status_code,omitempty"`
	FailCode                     string `json:"fail_code,omitempty"`
	FailSummary                  string `json:"fail_summary,omitempty"`
	// FailBody is retained only in the local DB as a sensitive internal field.
	// Public APIs, compatible payloads, and exports must use FailSummary instead.
	FailBody               string                  `json:"-"`
	ResponseMetadata       *ResponseHeaderMetadata `json:"response_metadata,omitempty"`
	ResponseMetadataJSON   string                  `json:"-"`
	HeaderQuotaRecoverAtMS int64                   `json:"header_quota_recover_at_ms,omitempty"`
	HeaderQuotaUsedPercent *float64                `json:"header_quota_used_percent,omitempty"`
	HeaderQuotaPlanType    string                  `json:"header_quota_plan_type,omitempty"`
	HeaderErrorKind        string                  `json:"header_error_kind,omitempty"`
	HeaderErrorCode        string                  `json:"header_error_code,omitempty"`
	HeaderTraceID          string                  `json:"header_trace_id,omitempty"`
	RawJSON                string                  `json:"raw_json,omitempty"`
	CreatedAtMS            int64                   `json:"created_at_ms"`
}

type Tokens struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	ReasoningTokens     int64 `json:"reasoning_tokens"`
	CachedTokens        int64 `json:"cached_tokens"`
	CacheTokens         int64 `json:"cache_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
}

// LongContextTokens preserves the portions of token aggregates that came from
// requests over a model-specific context threshold. It stays internal to
// aggregation and pricing so public usage payloads remain backward compatible.
type LongContextTokens struct {
	LongInputTokens         int64
	LongOutputTokens        int64
	LongCachedTokens        int64
	LongCacheReadTokens     int64
	LongCacheCreationTokens int64
}

// PricingBand identifies the exact price rule used to aggregate a request.
// ContextThresholdTokens is zero only for legacy/unclassified aggregates;
// classified base-rate requests use model.ModelPriceBaseContextThreshold.
type PricingBand struct {
	PricingModel           string
	ContextThresholdTokens int64
}

func (tokens *LongContextTokens) AddIfLongContext(input, output, cached, cacheRead, cacheCreation int64) {
	if tokens == nil || !IsLongContextInput(input) {
		return
	}
	tokens.LongInputTokens += input
	tokens.LongOutputTokens += output
	tokens.LongCachedTokens += cached
	tokens.LongCacheReadTokens += cacheRead
	tokens.LongCacheCreationTokens += cacheCreation
}

type Detail struct {
	Timestamp             string                  `json:"timestamp"`
	Source                string                  `json:"source"`
	AuthIndex             string                  `json:"auth_index,omitempty"`
	APIKeyHash            string                  `json:"api_key_hash,omitempty"`
	AccountSnapshot       string                  `json:"account_snapshot,omitempty"`
	AuthLabelSnapshot     string                  `json:"auth_label_snapshot,omitempty"`
	AuthFileSnapshot      string                  `json:"auth_file_snapshot,omitempty"`
	AuthProviderSnapshot  string                  `json:"auth_provider_snapshot,omitempty"`
	AuthAccountIDSnapshot string                  `json:"auth_account_id_snapshot,omitempty"`
	AuthProjectIDSnapshot string                  `json:"auth_project_id_snapshot,omitempty"`
	AuthSnapshotAtMS      int64                   `json:"auth_snapshot_at_ms,omitempty"`
	LatencyMS             *int64                  `json:"latency_ms,omitempty"`
	TTFTMS                *int64                  `json:"ttft_ms,omitempty"`
	RequestedModel        string                  `json:"requested_model,omitempty"`
	ResolvedModel         string                  `json:"resolved_model,omitempty"`
	ResponseModel         string                  `json:"response_model,omitempty"`
	SessionID             string                  `json:"session_id,omitempty"`
	ParentSessionID       string                  `json:"parent_session_id,omitempty"`
	AccessTokenSHA256     string                  `json:"access_token_sha256,omitempty"`
	Generate              *bool                   `json:"generate,omitempty"`
	Stream                *bool                   `json:"stream,omitempty"`
	ReasoningEffort       string                  `json:"reasoning_effort,omitempty"`
	ServiceTier           string                  `json:"service_tier,omitempty"`
	RequestServiceTier    string                  `json:"request_service_tier,omitempty"`
	ResponseServiceTier   string                  `json:"response_service_tier,omitempty"`
	CacheInputMode        string                  `json:"cache_input_mode,omitempty"`
	ExecutorType          string                  `json:"executor_type,omitempty"`
	Tokens                Tokens                  `json:"tokens"`
	Failed                bool                    `json:"failed"`
	FailStatusCode        int                     `json:"fail_status_code,omitempty"`
	FailSummary           string                  `json:"fail_summary,omitempty"`
	ResponseMetadata      *ResponseHeaderMetadata `json:"response_metadata,omitempty"`
}

type ModelAggregate struct {
	Details []Detail `json:"details"`
}

type APIAggregate struct {
	Models map[string]*ModelAggregate `json:"models"`
}

type Payload struct {
	TotalRequests int64                    `json:"total_requests"`
	SuccessCount  int64                    `json:"success_count"`
	FailureCount  int64                    `json:"failure_count"`
	TotalTokens   int64                    `json:"total_tokens"`
	APIs          map[string]*APIAggregate `json:"apis"`
}

const (
	maxFailCodeBytes                           = 64
	maxFailSummaryBytes                        = 4096
	maxClientIPBytes                           = 64
	maxXForwardedForBytes                      = 2048
	maxUserAgentBytes                          = 1024
	LongContextInputTokenThreshold             = int64(272_000)
	CacheInputModeIncluded                     = "included_in_input"
	CacheInputModeSeparate                     = "separate_from_input"
	CacheInputModeReadIncludedCreationSeparate = "read_included_creation_separate"
)

type CacheAccounting struct {
	Mode                string
	UncachedInputTokens int64
	TotalInputTokens    int64
	CacheReadTokens     int64
	CacheCreationTokens int64
}

type CacheInputContext struct {
	ExplicitMode     string
	ExecutorType     string
	Provider         string
	ProviderSnapshot string
	AuthType         string
	ResolvedModel    string
	RequestedModel   string
	DisplayModel     string
}

// EffectiveServiceTier returns the tier used for billing and aggregation.
// Codex reports default/auto even when Fast Mode was requested, so Codex uses
// the request tier. Other providers retain response-tier precedence.
func EffectiveServiceTier(context CacheInputContext, requestTier, legacyTier, responseTier string) string {
	identity := strings.ToLower(strings.Join([]string{
		context.ExecutorType,
		context.Provider,
		context.ProviderSnapshot,
		context.AuthType,
	}, " "))
	if strings.Contains(identity, "codex") {
		if requestTier != "" {
			return requestTier
		}
		if legacyTier != "" {
			return legacyTier
		}
		return responseTier
	}
	if responseTier != "" {
		return responseTier
	}
	if legacyTier != "" {
		return legacyTier
	}
	return requestTier
}

type RawCacheAccountingHints struct {
	ExplicitMode string
	// ImportedDerivedMode records a CPAMP export's accounting result, not
	// upstream explicit provenance. Only marked import payloads supply it.
	ImportedDerivedMode string
	ExplicitTotal       int64
	HasExplicitTotal    bool
	ValidPayload        bool
}

const (
	importedCacheAccountingFormat                 = "cpamp_usage_export"
	canonicalTokenAccountingSchemaVersion   int64 = 2
	maxCanonicalJSONInteger                 int64 = (1 << 53) - 1
	canonicalTokenAccountingQualityComplete       = "complete"
)

type canonicalTokenInputBreakdown struct {
	TotalTokens      int64
	UncachedTokens   int64
	CacheReadTokens  int64
	CacheWriteTokens int64
}

type canonicalTokenOutputBreakdown struct {
	TotalTokens        int64
	NonReasoningTokens int64
	ReasoningTokens    int64
}

type canonicalTokenBreakdown struct {
	TotalTokens int64
	Input       canonicalTokenInputBreakdown
	Output      canonicalTokenOutputBreakdown
}

func NormalizeCacheAccounting(context CacheInputContext, inputTokens, cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens int64) CacheAccounting {
	mode := InferCacheInputMode(context, cacheReadTokens, cacheCreationTokens)
	return normalizeCacheAccountingForMode(mode, inputTokens, cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens)
}

func normalizeCacheAccountingForMode(mode string, inputTokens, cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens int64) CacheAccounting {
	input := maxInt64(inputTokens, 0)
	cacheRead := CompatibleCachedTokens(cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens) + maxInt64(cacheReadTokens, 0)
	cacheCreation := maxInt64(cacheCreationTokens, 0)
	accounting := CacheAccounting{
		Mode:                mode,
		CacheReadTokens:     cacheRead,
		CacheCreationTokens: cacheCreation,
	}
	switch mode {
	case CacheInputModeSeparate:
		accounting.UncachedInputTokens = input
		accounting.TotalInputTokens = input + cacheRead + cacheCreation
	case CacheInputModeReadIncludedCreationSeparate:
		accounting.UncachedInputTokens = maxInt64(input-cacheRead, 0)
		accounting.TotalInputTokens = input + cacheCreation
	default:
		accounting.UncachedInputTokens = maxInt64(input-cacheRead-cacheCreation, 0)
		accounting.TotalInputTokens = input
	}
	return accounting
}

func NormalizeCacheAccountingWithRawJSON(
	context CacheInputContext,
	raw string,
	inputTokens, outputTokens, reasoningTokens, totalTokens int64,
	cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens int64,
) CacheAccounting {
	accounting := NormalizeCacheAccounting(
		context,
		inputTokens,
		cachedTokens,
		cacheTokens,
		cacheReadTokens,
		cacheCreationTokens,
	)
	if _, strong := classifyStrongCacheInputMode(context); strong {
		return accounting
	}
	if breakdown, ok := canonicalTokenBreakdownFromJSON(raw); ok {
		if canonical, valid := canonicalCacheAccounting(
			breakdown,
			inputTokens,
			outputTokens,
			reasoningTokens,
			totalTokens,
			cachedTokens,
			cacheTokens,
			cacheReadTokens,
			cacheCreationTokens,
		); valid {
			return canonical
		}
	}
	// Sanitized JSONL exports omit canonical raw evidence. Keep their marked
	// derived result across migration without reclassifying it as raw explicit
	// mode or trusting arbitrary persisted cache_input_mode columns.
	if _, known := classifyCacheInputMode(context); !known {
		if mode := RawCacheAccountingHintsFromJSON(raw).ImportedDerivedMode; mode != "" {
			return normalizeCacheAccountingForMode(mode, inputTokens, cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens)
		}
	}
	return accounting
}

func canonicalTokenBreakdownFromJSON(raw string) (canonicalTokenBreakdown, bool) {
	return canonicalTokenBreakdownFromJSONDepth(raw, 0)
}

func canonicalTokenBreakdownFromJSONDepth(raw string, depth int) (canonicalTokenBreakdown, bool) {
	if depth > 1 || strings.TrimSpace(raw) == "" || !json.Valid([]byte(raw)) {
		return canonicalTokenBreakdown{}, false
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return canonicalTokenBreakdown{}, false
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return canonicalTokenBreakdown{}, false
	}
	if breakdown, ok := parseCanonicalTokenBreakdownRecord(record); ok {
		return breakdown, true
	}
	if detail, ok := record["detail"].(map[string]any); ok {
		if breakdown, ok := parseCanonicalTokenBreakdownRecord(detail); ok {
			return breakdown, true
		}
		if nestedRaw := readString(detail, "raw_json", "rawJson"); nestedRaw != "" {
			if breakdown, ok := canonicalTokenBreakdownFromJSONDepth(nestedRaw, depth+1); ok {
				return breakdown, true
			}
		}
	}
	if nestedRaw := readString(record, "raw_json", "rawJson"); nestedRaw != "" {
		return canonicalTokenBreakdownFromJSONDepth(nestedRaw, depth+1)
	}
	return canonicalTokenBreakdown{}, false
}

func parseCanonicalTokenBreakdownRecord(record map[string]any) (canonicalTokenBreakdown, bool) {
	accountingVersion, ok := canonicalJSONInt(record, "accounting_version")
	if !ok || accountingVersion != canonicalTokenAccountingSchemaVersion {
		return canonicalTokenBreakdown{}, false
	}
	breakdownRecord, ok := record["token_breakdown"].(map[string]any)
	if !ok {
		return canonicalTokenBreakdown{}, false
	}
	schemaVersion, ok := canonicalJSONInt(breakdownRecord, "schema_version")
	if !ok || schemaVersion != canonicalTokenAccountingSchemaVersion {
		return canonicalTokenBreakdown{}, false
	}
	quality, ok := breakdownRecord["quality"].(string)
	if !ok || strings.TrimSpace(quality) != canonicalTokenAccountingQualityComplete {
		return canonicalTokenBreakdown{}, false
	}
	unclassified, ok := canonicalJSONInt(breakdownRecord, "unclassified_tokens")
	if !ok || unclassified != 0 {
		return canonicalTokenBreakdown{}, false
	}
	total, ok := canonicalJSONInt(breakdownRecord, "total_tokens")
	if !ok {
		return canonicalTokenBreakdown{}, false
	}
	inputRecord, ok := breakdownRecord["input"].(map[string]any)
	if !ok {
		return canonicalTokenBreakdown{}, false
	}
	outputRecord, ok := breakdownRecord["output"].(map[string]any)
	if !ok {
		return canonicalTokenBreakdown{}, false
	}

	inputTotal, okInputTotal := canonicalJSONInt(inputRecord, "total_tokens")
	uncached, okUncached := canonicalJSONInt(inputRecord, "uncached_tokens")
	cacheRead, okCacheRead := canonicalJSONInt(inputRecord, "cache_read_tokens")
	cacheWrite, okCacheWrite := canonicalJSONInt(inputRecord, "cache_write_tokens")
	outputTotal, okOutputTotal := canonicalJSONInt(outputRecord, "total_tokens")
	nonReasoning, okNonReasoning := canonicalJSONInt(outputRecord, "non_reasoning_tokens")
	reasoning, okReasoning := canonicalJSONInt(outputRecord, "reasoning_tokens")
	if !okInputTotal || !okUncached || !okCacheRead || !okCacheWrite ||
		!okOutputTotal || !okNonReasoning || !okReasoning {
		return canonicalTokenBreakdown{}, false
	}
	if inputTotal != uncached+cacheRead+cacheWrite ||
		outputTotal != nonReasoning+reasoning ||
		total != inputTotal+outputTotal {
		return canonicalTokenBreakdown{}, false
	}
	return canonicalTokenBreakdown{
		TotalTokens: total,
		Input: canonicalTokenInputBreakdown{
			TotalTokens:      inputTotal,
			UncachedTokens:   uncached,
			CacheReadTokens:  cacheRead,
			CacheWriteTokens: cacheWrite,
		},
		Output: canonicalTokenOutputBreakdown{
			TotalTokens:        outputTotal,
			NonReasoningTokens: nonReasoning,
			ReasoningTokens:    reasoning,
		},
	}, true
}

func canonicalJSONInt(record map[string]any, key string) (int64, bool) {
	value, ok := record[key]
	if !ok {
		return 0, false
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := number.Int64()
	if err != nil || parsed < 0 || parsed > maxCanonicalJSONInteger {
		return 0, false
	}
	return parsed, true
}

func canonicalCacheAccounting(
	breakdown canonicalTokenBreakdown,
	inputTokens, outputTokens, reasoningTokens, totalTokens int64,
	cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens int64,
) (CacheAccounting, bool) {
	if inputTokens < 0 || outputTokens < 0 || reasoningTokens < 0 || totalTokens < 0 ||
		cachedTokens < 0 || cacheTokens < 0 || cacheReadTokens < 0 || cacheCreationTokens < 0 {
		return CacheAccounting{}, false
	}
	if totalTokens != breakdown.TotalTokens ||
		reasoningTokens != breakdown.Output.ReasoningTokens ||
		(outputTokens != breakdown.Output.TotalTokens &&
			outputTokens != breakdown.Output.NonReasoningTokens) {
		return CacheAccounting{}, false
	}
	if cacheReadTokens != breakdown.Input.CacheReadTokens ||
		cacheCreationTokens != breakdown.Input.CacheWriteTokens {
		return CacheAccounting{}, false
	}
	if CompatibleCachedTokens(cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens) != 0 {
		return CacheAccounting{}, false
	}
	if breakdown.Input.CacheReadTokens == 0 && breakdown.Input.CacheWriteTokens == 0 {
		return CacheAccounting{}, false
	}

	mode := ""
	switch {
	case inputTokens == breakdown.Input.TotalTokens:
		mode = CacheInputModeIncluded
	case breakdown.Input.CacheReadTokens > 0 &&
		breakdown.Input.CacheWriteTokens > 0 &&
		inputTokens == breakdown.Input.UncachedTokens+breakdown.Input.CacheReadTokens:
		mode = CacheInputModeReadIncludedCreationSeparate
	case inputTokens == breakdown.Input.UncachedTokens:
		mode = CacheInputModeSeparate
	default:
		return CacheAccounting{}, false
	}
	accounting := NormalizeCacheAccounting(
		CacheInputContext{ExplicitMode: mode},
		inputTokens,
		cachedTokens,
		cacheTokens,
		cacheReadTokens,
		cacheCreationTokens,
	)
	if accounting.UncachedInputTokens != breakdown.Input.UncachedTokens ||
		accounting.TotalInputTokens != breakdown.Input.TotalTokens ||
		accounting.CacheReadTokens != breakdown.Input.CacheReadTokens ||
		accounting.CacheCreationTokens != breakdown.Input.CacheWriteTokens {
		return CacheAccounting{}, false
	}
	return accounting, true
}

func ValidateArchiveDerivedFields(event Event) error {
	if !event.PreserveArchiveDerivedFields {
		return nil
	}
	mode := normalizeCacheInputMode(event.CacheInputMode)
	if mode != CacheInputModeIncluded &&
		mode != CacheInputModeSeparate &&
		mode != CacheInputModeReadIncludedCreationSeparate {
		return fmt.Errorf("archive cache input mode %q is invalid", event.CacheInputMode)
	}
	for _, field := range []struct {
		name  string
		value int64
	}{
		{name: "normalized_uncached_input_tokens", value: event.NormalizedUncachedInputTokens},
		{name: "normalized_total_input_tokens", value: event.NormalizedTotalInputTokens},
		{name: "normalized_cache_read_tokens", value: event.NormalizedCacheReadTokens},
		{name: "normalized_cache_creation_tokens", value: event.NormalizedCacheCreationTokens},
		{name: "total_tokens", value: event.TotalTokens},
	} {
		if field.value < 0 {
			return fmt.Errorf("archive %s must not be negative", field.name)
		}
	}
	return nil
}

func InferCacheInputMode(context CacheInputContext, cacheReadTokens, cacheCreationTokens int64) string {
	if mode, ok := classifyCacheInputMode(context); ok {
		return mode
	}
	if cacheReadTokens > 0 || cacheCreationTokens > 0 {
		return CacheInputModeSeparate
	}
	return CacheInputModeIncluded
}

func classifyStrongCacheInputMode(context CacheInputContext) (string, bool) {
	mode := normalizeCacheInputMode(context.ExplicitMode)
	if mode == CacheInputModeIncluded || mode == CacheInputModeSeparate || mode == CacheInputModeReadIncludedCreationSeparate {
		return mode, true
	}
	if classified, ok := classifyExecutorCacheInputMode(context.ExecutorType); ok {
		return classified, true
	}
	return "", false
}

func classifyCacheInputMode(context CacheInputContext) (string, bool) {
	if classified, ok := classifyStrongCacheInputMode(context); ok {
		return classified, true
	}
	for _, provider := range []string{context.Provider, context.ProviderSnapshot, context.AuthType} {
		if classified, ok := classifyProviderCacheInputMode(provider); ok {
			return classified, true
		}
	}
	for _, model := range []string{context.ResolvedModel, context.RequestedModel, context.DisplayModel} {
		if classified, ok := classifyModelCacheInputMode(model); ok {
			return classified, true
		}
	}
	return "", false
}

func normalizeCacheInputMode(mode string) string {
	return strings.ToLower(strings.TrimSpace(mode))
}

func classifyExecutorCacheInputMode(executorType string) (string, bool) {
	executor := strings.ToLower(strings.TrimSpace(executorType))
	if executor == "" {
		return "", false
	}
	if executor == "devinexecutor" {
		return CacheInputModeReadIncludedCreationSeparate, true
	}
	if strings.Contains(executor, "claude") {
		return CacheInputModeSeparate, true
	}
	for _, marker := range []string{
		"openaicompat", "openai_compat", "openai-compat", "openai",
		"codex", "gemini", "aistudio", "ai_studio", "ai-studio",
		"antigravity", "xai", "kimi",
	} {
		if strings.Contains(executor, marker) {
			return CacheInputModeIncluded, true
		}
	}
	return "", false
}

func classifyProviderCacheInputMode(provider string) (string, bool) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return "", false
	}
	if provider == "devin" || strings.HasPrefix(provider, "devin/") {
		return CacheInputModeReadIncludedCreationSeparate, true
	}
	if strings.Contains(provider, "anthropic") || strings.Contains(provider, "claude") {
		return CacheInputModeSeparate, true
	}
	for _, marker := range []string{
		"openai", "codex", "gemini", "vertex", "aistudio", "ai_studio",
		"ai-studio", "interaction", "antigravity", "xai", "kimi", "moonshot",
	} {
		if strings.Contains(provider, marker) {
			return CacheInputModeIncluded, true
		}
	}
	return "", false
}

func classifyModelCacheInputMode(model string) (string, bool) {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return "", false
	}
	if model == "devin" || strings.HasPrefix(model, "devin/") {
		return CacheInputModeReadIncludedCreationSeparate, true
	}
	if strings.Contains(model, "anthropic") || strings.Contains(model, "claude") {
		return CacheInputModeSeparate, true
	}
	for _, marker := range []string{
		"gpt-", "openai", "codex", "gemini", "vertex", "aistudio",
		"antigravity", "grok", "xai", "kimi", "moonshot",
	} {
		if strings.Contains(model, marker) {
			return CacheInputModeIncluded, true
		}
	}
	return "", false
}

func ReasoningTokensSeparateFromOutput(context CacheInputContext) bool {
	for _, model := range []string{context.ResolvedModel, context.RequestedModel, context.DisplayModel} {
		m := strings.ToLower(strings.TrimSpace(model))
		if m == "" {
			continue
		}
		if strings.Contains(m, "gemini") {
			return true
		}
		if strings.Contains(m, "claude") || strings.Contains(m, "anthropic") ||
			strings.Contains(m, "gpt-") || strings.Contains(m, "openai") ||
			strings.Contains(m, "o1") || strings.Contains(m, "o3") || strings.Contains(m, "o4") ||
			strings.Contains(m, "codex") {
			return false
		}
	}
	for _, field := range []string{context.ExecutorType, context.Provider, context.ProviderSnapshot, context.AuthType} {
		v := strings.ToLower(strings.TrimSpace(field))
		if v == "" {
			continue
		}
		for _, marker := range []string{"gemini", "aistudio", "ai_studio", "ai-studio"} {
			if strings.Contains(v, marker) {
				return true
			}
		}
	}
	return false
}

// SQLReasoningTokensSeparateFromOutputExpression returns a SQLite boolean
// integer expression (1 or 0) mirroring ReasoningTokensSeparateFromOutput.
func SQLReasoningTokensSeparateFromOutputExpression(
	resolvedCol, requestedCol, displayCol, executorCol, providerCol, providerSnapshotCol, authTypeCol string,
) string {
	norm := func(col string) string {
		return "lower(trim(coalesce(" + col + ", '')))"
	}
	isGeminiModel := func(col string) string {
		return "instr(" + norm(col) + ", 'gemini') > 0"
	}
	isInclusiveModel := func(col string) string {
		m := norm(col)
		return "(instr(" + m + ", 'claude') > 0 or instr(" + m + ", 'anthropic') > 0 or " +
			"instr(" + m + ", 'gpt-') > 0 or instr(" + m + ", 'openai') > 0 or " +
			"instr(" + m + ", 'o1') > 0 or instr(" + m + ", 'o3') > 0 or " +
			"instr(" + m + ", 'o4') > 0 or instr(" + m + ", 'codex') > 0)"
	}
	isGeminiProvider := func(col string) string {
		v := norm(col)
		return "(instr(" + v + ", 'gemini') > 0 or instr(" + v + ", 'aistudio') > 0 or " +
			"instr(" + v + ", 'ai_studio') > 0 or instr(" + v + ", 'ai-studio') > 0)"
	}
	return "(case " +
		"when " + isGeminiModel(resolvedCol) + " then 1 " +
		"when " + isInclusiveModel(resolvedCol) + " then 0 " +
		"when " + isGeminiModel(requestedCol) + " then 1 " +
		"when " + isInclusiveModel(requestedCol) + " then 0 " +
		"when " + isGeminiModel(displayCol) + " then 1 " +
		"when " + isInclusiveModel(displayCol) + " then 0 " +
		"when " + isGeminiProvider(executorCol) + " or " + isGeminiProvider(providerCol) + " or " +
		isGeminiProvider(providerSnapshotCol) + " or " + isGeminiProvider(authTypeCol) + " then 1 " +
		"else 0 end)"
}

func RawCacheAccountingHintsFromJSON(raw string) RawCacheAccountingHints {
	return rawCacheAccountingHintsFromJSON(raw, 0)
}

func rawCacheAccountingHintsFromJSON(raw string, depth int) RawCacheAccountingHints {
	if depth > 1 || strings.TrimSpace(raw) == "" {
		return RawCacheAccountingHints{}
	}
	var payload any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return RawCacheAccountingHints{}
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return RawCacheAccountingHints{}
	}
	hints := extractDirectRawCacheAccountingHints(record)
	if detail, ok := record["detail"].(map[string]any); ok {
		mergeRawCacheAccountingHints(&hints, extractDirectRawCacheAccountingHints(detail))
		if nestedRaw := readString(detail, "raw_json", "rawJson"); nestedRaw != "" {
			mergeRawCacheAccountingHints(&hints, rawCacheAccountingHintsFromJSON(nestedRaw, depth+1))
		}
	}
	if nestedRaw := readString(record, "raw_json", "rawJson"); nestedRaw != "" {
		mergeRawCacheAccountingHints(&hints, rawCacheAccountingHintsFromJSON(nestedRaw, depth+1))
	}
	return hints
}

func extractDirectRawCacheAccountingHints(record map[string]any) RawCacheAccountingHints {
	hints := RawCacheAccountingHints{ExplicitMode: cacheInputModeFromRecord(record), ValidPayload: true}
	if readString(record, "format") == importedCacheAccountingFormat {
		hints.ImportedDerivedMode = derivedCacheInputModeFromRecord(record)
	}
	if total, ok := explicitPositiveTotalFromRecord(record); ok {
		hints.ExplicitTotal = total
		hints.HasExplicitTotal = true
	}
	return hints
}

func mergeRawCacheAccountingHints(target *RawCacheAccountingHints, fallback RawCacheAccountingHints) {
	if target.ExplicitMode == "" {
		target.ExplicitMode = fallback.ExplicitMode
	}
	if target.ImportedDerivedMode == "" {
		target.ImportedDerivedMode = fallback.ImportedDerivedMode
	}
	if !target.HasExplicitTotal && fallback.HasExplicitTotal {
		target.ExplicitTotal = fallback.ExplicitTotal
		target.HasExplicitTotal = true
	}
}

func derivedCacheInputModeFromRecord(record map[string]any) string {
	mode := normalizeCacheInputMode(readString(record, "derived_cache_input_mode", "derivedCacheInputMode"))
	if mode == CacheInputModeIncluded || mode == CacheInputModeSeparate || mode == CacheInputModeReadIncludedCreationSeparate {
		return mode
	}
	return ""
}

func cacheInputModeFromRecord(record map[string]any) string {
	for _, parent := range []string{"tokens", "usage"} {
		mode := normalizeCacheInputMode(readStringFromNested(record, parent, "cache_input_mode", "cacheInputMode"))
		if mode == CacheInputModeIncluded || mode == CacheInputModeSeparate || mode == CacheInputModeReadIncludedCreationSeparate {
			return mode
		}
	}
	mode := normalizeCacheInputMode(readString(record, "cache_input_mode", "cacheInputMode"))
	if mode == CacheInputModeIncluded || mode == CacheInputModeSeparate || mode == CacheInputModeReadIncludedCreationSeparate {
		return mode
	}
	return ""
}

func explicitPositiveTotalFromRecord(record map[string]any) (int64, bool) {
	total := readNestedThenTopInt(record, []string{"total_tokens", "totalTokens", "total"})
	if total > 0 {
		return total, true
	}
	return 0, false
}

func IsLongContextInput(inputTokens int64) bool {
	return inputTokens > LongContextInputTokenThreshold
}

var (
	endpointPattern = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE|OPTIONS|HEAD)\s+(\S+)`)
	emailRegex      = regexp.MustCompile(`([A-Za-z0-9._%+\-])([A-Za-z0-9._%+\-]*)(@[A-Za-z0-9.\-]+\.[A-Za-z]{2,})`)
)

// CompatibleCachedTokens returns the legacy cached_tokens value after removing
// fine-grained cache dimensions. CPA's Claude parser mirrors cache read/create
// values into cached_tokens for older consumers, so public payloads must not
// expose both as independently addable token buckets.
func CompatibleCachedTokens(cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens int64) int64 {
	cached := cachedTokens
	if cacheTokens > cached {
		cached = cacheTokens
	}
	if cached <= 0 {
		return 0
	}
	fineGrained := int64(0)
	if cacheReadTokens > 0 {
		fineGrained += cacheReadTokens
	}
	if cacheCreationTokens > 0 {
		fineGrained += cacheCreationTokens
	}
	if cached <= fineGrained {
		return 0
	}
	return cached - fineGrained
}

// CacheHitTotals computes a hit-rate numerator from normalized aggregate token
// buckets. inputTokens must be the normalized total input produced by
// NormalizeCacheAccounting or repository aggregation.
func CacheHitTotals(modelName string, inputTokens, cachedTokens, cacheReadTokens, cacheCreationTokens int64) (int64, int64) {
	_ = modelName
	_ = cacheCreationTokens
	input := maxInt64(inputTokens, 0)
	cached := maxInt64(cachedTokens, 0)
	cacheRead := maxInt64(cacheReadTokens, 0)
	hitTokens := cached + cacheRead
	return hitTokens, input
}

func CacheHitRate(modelName string, inputTokens, cachedTokens, cacheReadTokens, cacheCreationTokens int64) float64 {
	hitTokens, totalInput := CacheHitTotals(modelName, inputTokens, cachedTokens, cacheReadTokens, cacheCreationTokens)
	return CacheHitRateFromTotals(hitTokens, totalInput)
}

func CacheHitRateFromTotals(hitTokens, inputTokens int64) float64 {
	if inputTokens <= 0 {
		return 0
	}
	rate := float64(maxInt64(hitTokens, 0)) / float64(inputTokens)
	if rate > 1 {
		return 1
	}
	return rate
}

func NormalizeRaw(raw []byte) (Event, error) {
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Event{}, err
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return Event{}, fmt.Errorf("usage payload is not a JSON object")
	}
	clearConflictingClaudeRawHeaders(raw, record)

	timestampMS, timestamp := readTimestamp(record)
	method := strings.ToUpper(readString(record, "method", "http_method", "httpMethod"))
	path := readString(record, "path", "url_path", "urlPath", "route")
	endpoint := readString(record, "endpoint", "api", "request", "operation")
	if endpoint == "" && method != "" && path != "" {
		endpoint = method + " " + path
	}
	if endpoint != "" {
		if match := endpointPattern.FindStringSubmatch(endpoint); len(match) == 3 {
			if method == "" {
				method = strings.ToUpper(match[1])
			}
			if path == "" {
				path = match[2]
			}
		}
	}
	if endpoint == "" {
		endpoint = "-"
	}

	inputTokens, outputTokens, reasoningTokens, cachedTokens, cacheTokens, cacheReadTokens, cacheCreationTokens, totalTokens := readTokenFields(record)

	latencyMS := readOptionalInt(record, "latency_ms", "latencyMs", "duration_ms", "durationMs", "elapsed_ms", "elapsedMs")
	ttftMS := readOptionalInt(record, "ttft_ms", "ttftMs", "time_to_first_token_ms", "timeToFirstTokenMs")
	failed := readFailed(record)
	failStatusCode, failCode, failBody := readFailFields(record)
	failSummary := FailSummaryFromBody(failBody)
	if failed && failCode == "" {
		failCode = DeriveFallbackFailCode(failSummary, failBody, failStatusCode)
	}
	redacted := redactValue(payload)
	redactedJSON, _ := json.Marshal(redacted)
	sourceRaw := readString(record, "source", "api_key", "apiKey", "key", "account", "email")
	source := maskSource(sourceRaw)
	apiKey := readString(record, "api_key", "apiKey", "key")
	authIndex := readString(record, "auth_index", "authIndex", "AuthIndex")
	requestedModel := readString(record, "alias", "requested_model", "requestedModel")
	resolvedModel := readString(record, "resolved_model", "resolvedModel", "model", "model_name", "modelName")
	responseModel := readString(record, "response_model", "responseModel")
	sessionID := readString(record, "session_id", "sessionId")
	parentSessionID := readString(record, "parent_session_id", "parentSessionId")
	accessTokenSHA256 := readString(record, "access_token_sha256", "accessTokenSHA256", "accessTokenSha256")
	generate := readOptionalBool(record, "generate", "Generate")
	stream := readOptionalBool(record, "stream", "Stream")
	model := requestedModel
	if model == "" {
		model = resolvedModel
	}
	provider := readString(record, "provider", "type", "auth_type", "authType")
	executorType := readString(record, "executor_type", "executorType")
	claudeSourceAccount := ""
	if strings.EqualFold(strings.TrimSpace(provider), "claude") && sourceRaw != "" && !strings.Contains(sourceRaw, "***") {
		if normalized, ok := usageidentity.NormalizeClaudeAccountSnapshot(sourceRaw); ok {
			claudeSourceAccount = normalized
		}
	}
	authType := readString(record, "auth_type", "authType")
	clientIP := readString(record, "client_ip", "clientIp")
	xForwardedFor := readString(record, "x_forwarded_for", "xForwardedFor")
	userAgent := readString(record, "user_agent", "userAgent")
	// CPA v8.0.39+ reports effective_service_tier: the tier actually sent
	// upstream after protocol translation and payload rules. service_tier keeps
	// the client's original value, which stays "auto" when a payload override
	// injects priority, so the effective tier wins whenever CPA provides it.
	requestServiceTier := firstTrimmedString(record, "effective_service_tier", "effectiveServiceTier")
	if requestServiceTier == "" {
		requestServiceTier = firstTrimmedString(record, "request_service_tier", "requestServiceTier", "service_tier", "serviceTier")
	}
	responseServiceTier := firstTrimmedString(record, "response_service_tier", "responseServiceTier")
	authProviderSnapshot := readString(record, "auth_provider_snapshot", "authProviderSnapshot")
	explicitMode := cacheInputModeFromRecord(record)
	if explicitMode == "" {
		explicitMode = RawCacheAccountingHintsFromJSON(string(raw)).ExplicitMode
	}
	usageContext := CacheInputContext{
		ExplicitMode:     explicitMode,
		ExecutorType:     executorType,
		Provider:         provider,
		ProviderSnapshot: authProviderSnapshot,
		AuthType:         authType,
		ResolvedModel:    resolvedModel,
		RequestedModel:   requestedModel,
		DisplayModel:     model,
	}
	serviceTier := EffectiveServiceTier(usageContext, requestServiceTier, "", responseServiceTier)
	cacheAccounting := NormalizeCacheAccountingWithRawJSON(
		usageContext,
		string(raw),
		inputTokens,
		outputTokens,
		reasoningTokens,
		totalTokens,
		cachedTokens,
		cacheTokens,
		cacheReadTokens,
		cacheCreationTokens,
	)
	if totalTokens <= 0 {
		totalTokens = cacheAccounting.TotalInputTokens + maxInt64(outputTokens, 0)
		if ReasoningTokensSeparateFromOutput(usageContext) {
			totalTokens += maxInt64(reasoningTokens, 0)
		}
	}

	event := Event{
		RequestID:                     readString(record, "request_id", "requestId", "id"),
		ExecutionID:                   readString(record, "execution_id", "executionId"),
		TimestampMS:                   timestampMS,
		Timestamp:                     timestamp,
		Provider:                      provider,
		ExecutorType:                  executorType,
		Model:                         model,
		AnalyticsModel:                usageidentity.AnalyticsModelForRequest(model, requestedModel),
		RequestedModel:                requestedModel,
		ResolvedModel:                 resolvedModel,
		ResponseModel:                 responseModel,
		SessionID:                     sessionID,
		ParentSessionID:               parentSessionID,
		AccessTokenSHA256:             accessTokenSHA256,
		Generate:                      generate,
		Stream:                        stream,
		Endpoint:                      endpoint,
		Method:                        method,
		Path:                          path,
		ClientIP:                      clientIP,
		XForwardedFor:                 xForwardedFor,
		UserAgent:                     userAgent,
		AuthType:                      authType,
		AuthIndex:                     authIndex,
		Source:                        source,
		SourceHash:                    hashString(sourceRaw),
		APIKeyHash:                    hashString(apiKey),
		AccountSnapshot:               readString(record, "account_snapshot", "accountSnapshot"),
		ClaudeSourceAccount:           claudeSourceAccount,
		AuthLabelSnapshot:             readString(record, "auth_label_snapshot", "authLabelSnapshot"),
		AuthFileSnapshot:              readString(record, "auth_file_snapshot", "authFileSnapshot"),
		AuthProviderSnapshot:          authProviderSnapshot,
		AuthAccountIDSnapshot:         readString(record, "auth_account_id_snapshot", "authAccountIdSnapshot"),
		AuthProjectIDSnapshot:         readString(record, "auth_project_id_snapshot", "authProjectIdSnapshot", "project_id", "projectId"),
		AuthSnapshotAtMS:              readInt(record, "auth_snapshot_at_ms", "authSnapshotAtMs"),
		ReasoningEffort:               readString(record, "reasoning_effort", "reasoningEffort"),
		ServiceTier:                   serviceTier,
		RequestServiceTier:            requestServiceTier,
		ResponseServiceTier:           responseServiceTier,
		CacheInputMode:                cacheAccounting.Mode,
		InputTokens:                   inputTokens,
		OutputTokens:                  outputTokens,
		ReasoningTokens:               reasoningTokens,
		CachedTokens:                  cachedTokens,
		CacheTokens:                   cacheTokens,
		CacheReadTokens:               cacheReadTokens,
		CacheCreationTokens:           cacheCreationTokens,
		NormalizedUncachedInputTokens: cacheAccounting.UncachedInputTokens,
		NormalizedTotalInputTokens:    cacheAccounting.TotalInputTokens,
		NormalizedCacheReadTokens:     cacheAccounting.CacheReadTokens,
		FailCode:                      failCode,
		NormalizedCacheCreationTokens: cacheAccounting.CacheCreationTokens,
		TotalTokens:                   totalTokens,
		LatencyMS:                     latencyMS,
		TTFTMS:                        ttftMS,
		Failed:                        failed,
		FailStatusCode:                int(failStatusCode),
		FailSummary:                   failSummary,
		FailBody:                      failBody,
		RawJSON:                       string(redactedJSON),
		CreatedAtMS:                   time.Now().UnixMilli(),
	}
	if event.Model == "" {
		event.Model = "-"
	}
	event.AnalyticsModel = usageidentity.AnalyticsModelForRequest(event.Model, event.RequestedModel)
	NormalizeRequestMetadata(&event)
	AttachResponseHeaderMetadata(&event, ResponseHeaderMetadataFromRawRecord(raw, record, time.UnixMilli(timestampMS)))
	event.EventHash = buildEventHash(event)
	return event, nil
}

func BuildPayload(events []Event) Payload {
	payload := Payload{APIs: map[string]*APIAggregate{}}
	for _, event := range events {
		payload.TotalRequests++
		if event.Failed {
			payload.FailureCount++
		} else {
			payload.SuccessCount++
		}
		payload.TotalTokens += event.TotalTokens

		endpoint := event.Endpoint
		if endpoint == "" {
			endpoint = "-"
		}
		apiEntry := payload.APIs[endpoint]
		if apiEntry == nil {
			apiEntry = &APIAggregate{Models: map[string]*ModelAggregate{}}
			payload.APIs[endpoint] = apiEntry
		}
		model := usageidentity.AnalyticsModelForRequest(event.Model, event.RequestedModel)
		if model == "" {
			model = "-"
		}
		modelEntry := apiEntry.Models[model]
		if modelEntry == nil {
			modelEntry = &ModelAggregate{}
			apiEntry.Models[model] = modelEntry
		}
		compatCachedTokens := CompatibleCachedTokens(
			event.CachedTokens,
			event.CacheTokens,
			event.CacheReadTokens,
			event.CacheCreationTokens,
		)
		requestedModel := event.RequestedModel
		if requestedModel == "" {
			requestedModel = event.Model
		}
		modelEntry.Details = append(modelEntry.Details, Detail{
			Timestamp:             event.Timestamp,
			Source:                event.Source,
			AuthIndex:             event.AuthIndex,
			APIKeyHash:            event.APIKeyHash,
			AccountSnapshot:       event.AccountSnapshot,
			AuthLabelSnapshot:     event.AuthLabelSnapshot,
			AuthFileSnapshot:      event.AuthFileSnapshot,
			AuthProviderSnapshot:  event.AuthProviderSnapshot,
			AuthAccountIDSnapshot: event.AuthAccountIDSnapshot,
			AuthProjectIDSnapshot: event.AuthProjectIDSnapshot,
			AuthSnapshotAtMS:      event.AuthSnapshotAtMS,
			LatencyMS:             event.LatencyMS,
			TTFTMS:                event.TTFTMS,
			RequestedModel:        requestedModel,
			ResolvedModel:         event.ResolvedModel,
			ResponseModel:         event.ResponseModel,
			SessionID:             event.SessionID,
			ParentSessionID:       event.ParentSessionID,
			AccessTokenSHA256:     event.AccessTokenSHA256,
			Generate:              event.Generate,
			Stream:                event.Stream,
			ReasoningEffort:       event.ReasoningEffort,
			ServiceTier:           event.ServiceTier,
			RequestServiceTier:    event.RequestServiceTier,
			ResponseServiceTier:   event.ResponseServiceTier,
			CacheInputMode:        event.CacheInputMode,
			ExecutorType:          event.ExecutorType,
			Failed:                event.Failed,
			FailStatusCode:        event.FailStatusCode,
			FailSummary:           event.FailSummary,
			ResponseMetadata:      event.ResponseMetadata,
			Tokens: Tokens{
				InputTokens:         event.InputTokens,
				OutputTokens:        event.OutputTokens,
				ReasoningTokens:     event.ReasoningTokens,
				CachedTokens:        compatCachedTokens,
				CacheTokens:         compatCachedTokens,
				CacheReadTokens:     event.CacheReadTokens,
				CacheCreationTokens: event.CacheCreationTokens,
				TotalTokens:         event.TotalTokens,
			},
		})
	}
	return payload
}

func readTimestamp(record map[string]any) (int64, string) {
	raw := first(record, "timestamp", "time", "created_at", "createdAt", "created", "request_time", "requestTime")
	now := time.Now()
	if raw == nil {
		return now.UnixMilli(), now.UTC().Format(time.RFC3339Nano)
	}
	switch value := raw.(type) {
	case float64:
		ms := int64(value)
		if ms < 10_000_000_000 {
			ms *= 1000
		}
		return ms, time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
	case string:
		trimmed := strings.TrimSpace(value)
		if number, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			if number < 10_000_000_000 {
				number *= 1000
			}
			return number, time.UnixMilli(number).UTC().Format(time.RFC3339Nano)
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
			if parsed, err := time.Parse(layout, trimmed); err == nil {
				return parsed.UnixMilli(), parsed.UTC().Format(time.RFC3339Nano)
			}
		}
	}
	return now.UnixMilli(), now.UTC().Format(time.RFC3339Nano)
}

func readTokenFields(record map[string]any) (int64, int64, int64, int64, int64, int64, int64, int64) {
	input := readNestedThenTopInt(record, []string{"input_tokens", "inputTokens", "prompt_tokens", "promptTokens"})
	output := readNestedThenTopInt(record, []string{"output_tokens", "outputTokens", "completion_tokens", "completionTokens"})
	reasoning := readNestedThenTopInt(record, []string{"reasoning_tokens", "reasoningTokens"})
	cached := readNestedThenTopInt(record, []string{"cached_tokens", "cachedTokens"})
	cache := readNestedThenTopInt(record, []string{"cache_tokens", "cacheTokens"})
	cacheRead := readNestedThenTopInt(record, []string{
		"cache_read_tokens",
		"cacheReadTokens",
		"cache_read_input_tokens",
		"cacheReadInputTokens",
	})
	cacheCreation := readNestedThenTopInt(record, []string{
		"cache_creation_tokens",
		"cacheCreationTokens",
		"cache_creation_input_tokens",
		"cacheCreationInputTokens",
		"cache_write_tokens",
		"cacheWriteTokens",
		"cache_write_input_tokens",
		"cacheWriteInputTokens",
	})
	total := readNestedThenTopInt(record, []string{"total_tokens", "totalTokens", "total"})
	return input, output, reasoning, cached, cache, cacheRead, cacheCreation, total
}

func readNestedThenTopInt(record map[string]any, keys []string) int64 {
	for _, parent := range []string{"tokens", "usage"} {
		if nested, ok := record[parent].(map[string]any); ok {
			if value := readFirstIntFrom(nested, keys...); value != 0 {
				return value
			}
		}
	}
	return readFirstIntFrom(record, keys...)
}

func readFailed(record map[string]any) bool {
	if value, ok := first(record, "failed", "is_failed", "isFailed").(bool); ok {
		return value
	}
	if value, ok := first(record, "success", "ok").(bool); ok {
		return !value
	}
	status := readInt(record, "status", "status_code", "statusCode", "http_status", "httpStatus")
	if status >= 400 {
		return true
	}
	return first(record, "error", "error_message", "errorMessage") != nil
}

func readFailFields(record map[string]any) (int64, string, string) {
	fail := map[string]any{}
	if nested, ok := first(record, "fail").(map[string]any); ok {
		fail = nested
	}
	statusCode := readIntFrom(fail, "status_code", "statusCode")
	if statusCode == 0 {
		statusCode = readInt(record, "fail_status_code", "failStatusCode")
	}
	failCode := readString(fail, "code")
	if failCode == "" {
		failCode = readString(record, "fail_code", "failCode")
	}
	body := readString(fail, "body")
	if body == "" {
		body = readString(record, "fail_body", "failBody")
	}
	return statusCode, SanitizeFailCode(failCode), body
}

// SanitizeFailCode normalizes a failure code to a lowercase, bounded ASCII slug
// (maximum 64 bytes) and drops values resembling credentials or email addresses.
var sensitiveFailCodePrefixPattern = regexp.MustCompile(`^(?:sk-|aiza|gh[pousr]_|github_pat_|xox[a-z0-9_-]*|hf_|glpat-|ya29\.|cpamp_|sess-|pk_(?:live|test)_|rk_(?:live|test)_|akia[0-9a-z]{12,})`)

func SanitizeFailCode(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" ||
		ContainsCredential(trimmed) ||
		SanitizeCredentialText(trimmed) != trimmed ||
		emailRegex.MatchString(trimmed) ||
		containsSensitiveFailCodeSegment(trimmed) {
		return ""
	}
	lower := strings.ToLower(trimmed)
	var b strings.Builder
	b.Grow(min(len(lower), maxFailCodeBytes))
	prevUnderscore := false
	for i := range len(lower) {
		c := lower[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == ':':
			b.WriteByte(c)
			prevUnderscore = false
		case c == '_' || c == '/' || c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if b.Len() > 0 && !prevUnderscore {
				b.WriteByte('_')
				prevUnderscore = true
			}
		}
		if b.Len() >= maxFailCodeBytes {
			break
		}
	}
	return strings.Trim(b.String(), "_.-:")
}

func containsSensitiveFailCodeSegment(value string) bool {
	segments := strings.FieldsFunc(value, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '/', '\\', '=', '?', '&', ',', ';', '|', '\'', '"', '(', ')', '[', ']', '{', '}', '<', '>':
			return true
		default:
			return false
		}
	})
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		lowerSeg := strings.ToLower(seg)
		if lowerSeg == "bearer" && len(segments) > 1 {
			return true
		}
		parts := strings.Split(seg, ":")
		for _, part := range parts {
			if part == "" {
				continue
			}
			lowerPart := strings.ToLower(part)
			if lowerPart == "bearer" && (len(segments) > 1 || len(parts) > 1) {
				return true
			}
			if strings.HasPrefix(part, "eyJ") || (strings.HasPrefix(lowerPart, "eyj") && len(part) >= 12) {
				return true
			}
			if sensitiveFailCodePrefixPattern.MatchString(lowerPart) {
				return true
			}
			if looksLikeJWTSegment(part) || looksLikeHighEntropyFailCodeToken(part) {
				return true
			}
			atoms := strings.FieldsFunc(part, func(r rune) bool {
				return r == '_' || r == '-' || r == '.'
			})
			for _, atom := range atoms {
				if looksLikeOpaqueFailCodeAtom(atom) {
					return true
				}
			}
		}
	}
	return false
}

func looksLikeJWTSegment(part string) bool {
	if len(part) < 30 || strings.Count(part, ".") != 2 {
		return false
	}
	chunks := strings.Split(part, ".")
	for _, chunk := range chunks {
		if len(chunk) < 8 {
			return false
		}
		for i := range len(chunk) {
			c := chunk[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
				return false
			}
		}
	}
	return true
}

func looksLikeOpaqueFailCodeAtom(atom string) bool {
	if len(atom) >= 32 {
		return true
	}
	if len(atom) < 16 {
		return false
	}
	hasLower := false
	hasUpper := false
	hasDigit := false
	allHex := true
	for i := range len(atom) {
		c := atom[i]
		switch {
		case c == '+' || c == '=':
			return true
		case c >= 'a' && c <= 'z':
			hasLower = true
			if c > 'f' {
				allHex = false
			}
		case c >= 'A' && c <= 'Z':
			hasUpper = true
			if c > 'F' {
				allHex = false
			}
		case c >= '0' && c <= '9':
			hasDigit = true
		default:
			allHex = false
		}
	}
	if allHex && len(atom) >= 20 && hasDigit && (hasLower || hasUpper) {
		return true
	}
	if hasLower && hasUpper && hasDigit {
		return true
	}
	if len(atom) >= 24 && hasDigit && (hasLower || hasUpper) {
		return true
	}
	return false
}

func looksLikeHighEntropyFailCodeToken(part string) bool {
	if len(part) < 24 {
		return false
	}
	var lowerCount, upperCount, digitCount, hexCount, alnumCount int
	var counts [256]int
	for i := range len(part) {
		c := part[i]
		counts[c]++
		switch {
		case c >= 'a' && c <= 'z':
			lowerCount++
			alnumCount++
			if c <= 'f' {
				hexCount++
			}
		case c >= 'A' && c <= 'Z':
			upperCount++
			alnumCount++
			if c <= 'F' {
				hexCount++
			}
		case c >= '0' && c <= '9':
			digitCount++
			alnumCount++
			hexCount++
		}
	}
	if alnumCount >= 32 && hexCount == alnumCount && digitCount >= 4 && (lowerCount+upperCount) >= 4 {
		return true
	}
	if lowerCount >= 3 && upperCount >= 3 && digitCount >= 3 {
		entropy := 0.0
		total := float64(len(part))
		for _, count := range counts {
			if count == 0 {
				continue
			}
			p := float64(count) / total
			entropy -= p * math.Log2(p)
		}
		if entropy >= 4.0 {
			return true
		}
	}
	return false
}

// ExtractFailCodeFromRawJSON extracts and sanitizes fail.code (or top-level
// fail_code / failCode) from a persisted raw JSON payload.
func ExtractFailCodeFromRawJSON(rawJSON string) string {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return ""
	}
	var payload any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return ""
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return ""
	}
	_, failCode, _ := readFailFields(record)
	return failCode
}

// NormalizePublicFailCode returns a canonical diagnostic code safe for API
// output. Storage sanitization alone does not make an upstream code public.
func NormalizePublicFailCode(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	switch code {
	case "context_canceled", "rate_limit_exceeded", "credits_exhausted", "insufficient_quota", "quota_exceeded",
		"overloaded_error", "service_unavailable", "server_error", "internal_error", "bad_gateway", "gateway_timeout",
		"upstream_timeout", "timeout", "model_not_found", "model_not_allowed", "permission_denied", "invalid_request_error",
		"authentication_error", "unauthorized", "forbidden", "bad_request", "too_many_requests", "no_available_channel",
		"admission_rejected", "stream_truncated", "force_cooldown", "client_canceled", "content_filter",
		"context_length_exceeded", "invalid_api_key", "billing_not_active",
		"code_400", "code_401", "code_403", "code_404", "code_408", "code_409", "code_422", "code_429", "code_499",
		"code_500", "code_502", "code_503", "code_504":
		return code
	default:
		return ""
	}
}

var fallbackFailCodeSemanticRules = []struct {
	code     string
	patterns []string
}{
	{
		code:     "stream_truncated",
		patterns: []string{"stream_truncated", "stream truncated"},
	},
	{
		code:     "force_cooldown",
		patterns: []string{"force_cooldown", "force cooldown"},
	},
	{
		code:     "credits_exhausted",
		patterns: []string{"credits exhausted", "quota exhausted", "insufficient_quota", "token plan", "用量上限"},
	},
	{
		code:     "rate_limit_exceeded",
		patterns: []string{"rate limit", "rate_limit", "too many requests", "upstream 429"},
	},
	{
		code:     "context_canceled",
		patterns: []string{"context canceled", "client closed", "request canceled"},
	},
	{
		code:     "timeout",
		patterns: []string{"context deadline exceeded", "timed out", "timeout"},
	},
	{
		code:     "no_available_channel",
		patterns: []string{"no available channel", "no auth available"},
	},
	{
		code:     "model_not_found",
		patterns: []string{"model_not_found", "model not found", "does not exist"},
	},
	{
		code:     "model_not_allowed",
		patterns: []string{"not allowed", "model_not_allowed"},
	},
	{
		code:     "admission_rejected",
		patterns: []string{"admission rejected"},
	},
}

// DeriveFallbackFailCode derives a bounded, sanitized lowercase ASCII fail_code
// from failSummary and failBody when explicit fail.code is absent. It never
// returns raw body text, credentials, emails, URLs, or free-form strings.
func DeriveFallbackFailCode(failSummary, failBody string, _ int64) string {
	// A structured semantic code is more specific than a text heuristic.
	// A generic HTTP code is less specific; retain it only as a last resort.
	var httpCode string
	for _, text := range []string{failBody, failSummary} {
		if code := extractStructuredJSONFallbackFailCode(text); code != "" {
			if !strings.HasPrefix(code, "code_") {
				return code
			}
			if httpCode == "" {
				httpCode = code
			}
		}
	}
	for _, text := range []string{failSummary, failBody} {
		if code := NormalizePublicFailCode(matchSemanticFallbackFailCode(text)); code != "" {
			return code
		}
	}
	return httpCode
}

func matchSemanticFallbackFailCode(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	for _, rule := range fallbackFailCodeSemanticRules {
		if rule.code == "model_not_allowed" && strings.Contains(lower, "method not allowed") {
			continue
		}
		for _, pattern := range rule.patterns {
			if strings.Contains(lower, pattern) {
				return rule.code
			}
		}
	}
	return ""
}

func extractStructuredJSONFallbackFailCode(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	search := trimmed
	for range 4 {
		idx := strings.IndexByte(search, '{')
		if idx < 0 {
			return ""
		}
		candidate := search[idx:]
		dec := json.NewDecoder(strings.NewReader(candidate))
		dec.UseNumber()
		var obj map[string]any
		if err := dec.Decode(&obj); err == nil && obj != nil {
			if code := extractStructuredFailCodeFromMap(obj); code != "" {
				return code
			}
		}
		if idx+1 >= len(search) {
			return ""
		}
		search = search[idx+1:]
	}
	return ""
}

func extractStructuredFailCodeFromMap(obj map[string]any) string {
	if errObj, ok := obj["error"].(map[string]any); ok {
		if code := normalizeStructuredFallbackFailCode(errObj["code"]); code != "" {
			return code
		}
		if dataObj, ok := errObj["data"].(map[string]any); ok {
			if code := normalizeStructuredFallbackFailCode(dataObj["code"]); code != "" {
				return code
			}
		}
		if code := normalizeStructuredFallbackFailCode(errObj["type"]); code != "" {
			return code
		}
	}
	if code := normalizeStructuredFallbackFailCode(obj["code"]); code != "" {
		return code
	}
	return ""
}

func normalizeStructuredFallbackFailCode(value any) string {
	switch v := value.(type) {
	case string:
		v = strings.TrimSpace(v)
		if len(v) == 3 && v[0] >= '0' && v[0] <= '9' {
			return NormalizePublicFailCode("code_" + v)
		}
		return NormalizePublicFailCode(v)
	case json.Number:
		return NormalizePublicFailCode("code_" + string(v))
	default:
		return ""
	}
}

func readOptionalBool(record map[string]any, keys ...string) *bool {
	raw := first(record, keys...)
	if raw == nil {
		return nil
	}
	switch value := raw.(type) {
	case bool:
		v := value
		return &v
	case string:
		trimmed := strings.ToLower(strings.TrimSpace(value))
		if trimmed == "true" || trimmed == "1" {
			v := true
			return &v
		}
		if trimmed == "false" || trimmed == "0" {
			v := false
			return &v
		}
	case float64:
		if value == 1 {
			v := true
			return &v
		}
		if value == 0 {
			v := false
			return &v
		}
	case int:
		if value == 1 {
			v := true
			return &v
		}
		if value == 0 {
			v := false
			return &v
		}
	case int64:
		if value == 1 {
			v := true
			return &v
		}
		if value == 0 {
			v := false
			return &v
		}
	case json.Number:
		if n, err := value.Int64(); err == nil {
			if n == 1 {
				v := true
				return &v
			}
			if n == 0 {
				v := false
				return &v
			}
		}
	}
	return nil
}

func readOptionalInt(record map[string]any, keys ...string) *int64 {
	value := readInt(record, keys...)
	if value == 0 && first(record, keys...) == nil {
		return nil
	}
	return &value
}

func readOptionalFloat(record map[string]any, keys ...string) *float64 {
	raw := first(record, keys...)
	if raw == nil {
		return nil
	}
	var value float64
	var err error
	switch number := raw.(type) {
	case json.Number:
		value, err = strconv.ParseFloat(number.String(), 64)
	case float64:
		value = number
	case string:
		value, err = strconv.ParseFloat(strings.TrimSpace(number), 64)
	default:
		return nil
	}
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func readString(record map[string]any, keys ...string) string {
	raw := first(record, keys...)
	if raw == nil {
		return ""
	}
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value)
	case json.Number:
		return value.String()
	case float64:
		if value == float64(int64(value)) {
			return strconv.FormatInt(int64(value), 10)
		}
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		return strings.TrimSpace(fmt.Sprint(value))
	}
}

func firstTrimmedString(record map[string]any, keys ...string) string {
	for _, key := range keys {
		raw, ok := record[key]
		if !ok {
			continue
		}
		value, ok := raw.(string)
		if !ok {
			continue
		}
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// NormalizeRequestMetadata applies the storage limits and character policy for
// downstream request metadata. Callers that construct Event values directly
// must normalize again at their persistence boundary.
func NormalizeRequestMetadata(event *Event) {
	if event == nil {
		return
	}
	event.ClientIP = sanitizeRequestMetadata(event.ClientIP, maxClientIPBytes)
	event.XForwardedFor = sanitizeRequestMetadata(event.XForwardedFor, maxXForwardedForBytes)
	event.UserAgent = sanitizeRequestMetadata(event.UserAgent, maxUserAgentBytes)
	event.FailCode = SanitizeFailCode(event.FailCode)
	if event.Failed && event.FailCode == "" && !event.PreserveArchiveDerivedFields {
		event.FailCode = DeriveFallbackFailCode(event.FailSummary, event.FailBody, int64(event.FailStatusCode))
	}
	if normalized := NormalizeClientCategory(event.ClientCategory); normalized != "" {
		event.ClientCategory = normalized
	} else {
		event.ClientCategory = ClassifyUserAgent(event.UserAgent)
	}
}

func sanitizeRequestMetadata(value string, maxBytes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || !unicode.IsGraphic(r) {
			return ' '
		}
		return r
	}, value)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if maxBytes <= 0 || len(cleaned) <= maxBytes {
		return cleaned
	}
	return truncateUTF8Bytes(cleaned, maxBytes)
}

func readStringFromNested(record map[string]any, parent string, keys ...string) string {
	nested, ok := record[parent].(map[string]any)
	if !ok {
		return ""
	}
	return readString(nested, keys...)
}

func readInt(record map[string]any, keys ...string) int64 {
	return readIntFrom(record, keys...)
}

func readFirstIntFrom(record map[string]any, keys ...string) int64 {
	for _, key := range keys {
		value := readIntFrom(record, key)
		if value != 0 {
			return value
		}
	}
	return 0
}

func readIntFrom(record map[string]any, keys ...string) int64 {
	raw := first(record, keys...)
	switch value := raw.(type) {
	case float64:
		return int64(value)
	case int64:
		return value
	case int:
		return int64(value)
	case json.Number:
		number, _ := value.Int64()
		return number
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		return parsed
	default:
		return 0
	}
}

func first(record map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := record[key]; ok {
			return value
		}
	}
	return nil
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

func hashString(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

func buildEventHash(event Event) string {
	parts := []string{
		event.RequestID,
		event.Timestamp,
		event.Endpoint,
		event.Model,
		event.AuthIndex,
		event.SourceHash,
		strconv.FormatInt(event.InputTokens, 10),
		strconv.FormatInt(event.OutputTokens, 10),
		strconv.FormatInt(event.ReasoningTokens, 10),
		strconv.FormatInt(maxInt64(event.CachedTokens, event.CacheTokens), 10),
		strconv.FormatBool(event.Failed),
	}
	if event.LatencyMS != nil {
		parts = append(parts, strconv.FormatInt(*event.LatencyMS, 10))
	}
	if execID := strings.TrimSpace(event.ExecutionID); execID != "" {
		parts = append(parts, "exec:"+execID)
	}
	return hashString(strings.Join(parts, "|"))
}

func maskSource(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "@") {
		parts := strings.SplitN(trimmed, "@", 2)
		prefix := parts[0]
		if len(prefix) > 3 {
			prefix = prefix[:3]
		}
		return prefix + "***@" + parts[1]
	}
	if ContainsCredential(trimmed) {
		sum := sha256.Sum256([]byte(trimmed))
		return "h:" + hex.EncodeToString(sum[:])
	}
	if looksSecret(trimmed) {
		if len(trimmed) <= 8 {
			return "m:****"
		}
		return "m:" + trimmed[:4] + "..." + trimmed[len(trimmed)-4:]
	}
	return trimmed
}

func looksSecret(value string) bool {
	if strings.ContainsAny(value, " /\\") {
		return false
	}
	return strings.HasPrefix(value, "sk-") || strings.HasPrefix(value, "AIza") || len(value) >= 32
}

func FailSummaryFromBody(body string) string {
	summary := strings.TrimSpace(body)
	if summary == "" {
		return ""
	}
	summary = SanitizeCredentialText(summary)
	summary = emailRegex.ReplaceAllString(summary, `${1}***${3}`)
	return truncateUTF8Bytes(strings.TrimSpace(summary), maxFailSummaryBytes)
}

func SafeRawJSON(raw string) string {
	return SanitizeJSONForPersistence(raw)
}

func truncateUTF8Bytes(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	limit := maxBytes
	suffix := ""
	if maxBytes > 3 {
		limit = maxBytes - 3
		suffix = "..."
	}
	var builder strings.Builder
	for _, r := range value {
		size := utf8.RuneLen(r)
		if size < 0 {
			size = len(string(r))
		}
		if builder.Len()+size > limit {
			break
		}
		builder.WriteRune(r)
	}
	return strings.TrimSpace(builder.String()) + suffix
}

func redactValue(value any) any {
	return sanitizeJSONValue(value)
}

func isSecretKey(key string) bool {
	return isSecretFieldKey(key)
}

func requestMetadataMaxBytes(normalizedKey string) (int, bool) {
	switch normalizedKey {
	case "client_ip", "clientip":
		return maxClientIPBytes, true
	case "x_forwarded_for", "xforwardedfor":
		return maxXForwardedForBytes, true
	case "user_agent", "useragent":
		return maxUserAgentBytes, true
	default:
		return 0, false
	}
}

func stringValue(raw any) string {
	switch value := raw.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(value)
	}
}
