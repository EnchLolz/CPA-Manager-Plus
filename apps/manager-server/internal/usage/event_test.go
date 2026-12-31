package usage

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"
	"testing"
)

func TestCacheHitRateUsesNormalizedInputTotals(t *testing.T) {
	tests := []struct {
		name          string
		model         string
		input         int64
		cached        int64
		cacheRead     int64
		cacheCreation int64
		want          float64
	}{
		{
			name:   "legacy openai cache is included in input",
			model:  "gpt-5.4",
			input:  1_000,
			cached: 400,
			want:   0.4,
		},
		{
			name:          "anthropic fine grained cache is outside input",
			model:         "claude-sonnet-4",
			input:         450,
			cacheRead:     300,
			cacheCreation: 50,
			want:          300.0 / 450.0,
		},
		{
			name:          "gpt 5.6 fine grained cache is included in input",
			model:         "openai/gpt-5.6-sol",
			input:         152_600,
			cacheRead:     151_000,
			cacheCreation: 1_000,
			want:          151_000.0 / 152_600.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CacheHitRate(tt.model, tt.input, tt.cached, tt.cacheRead, tt.cacheCreation)
			if math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("cache hit rate = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNormalizeCacheAccounting(t *testing.T) {
	tests := []struct {
		name      string
		context   CacheInputContext
		input     int64
		cached    int64
		read      int64
		creation  int64
		wantMode  string
		wantInput int64
		wantTotal int64
		wantRead  int64
	}{
		{name: "openai mirror is included", context: CacheInputContext{Provider: "openai", DisplayModel: "gpt-5.4"}, input: 1_000, cached: 400, read: 400, wantMode: CacheInputModeIncluded, wantInput: 600, wantTotal: 1_000, wantRead: 400},
		{name: "gpt 5.6 read and write are included", context: CacheInputContext{ExplicitMode: CacheInputModeIncluded, DisplayModel: "gpt-5.6-sol"}, input: 1_000, read: 300, creation: 100, wantMode: CacheInputModeIncluded, wantInput: 600, wantTotal: 1_000, wantRead: 300},
		{name: "claude cache is separate", context: CacheInputContext{ExplicitMode: CacheInputModeSeparate, DisplayModel: "claude-sonnet-4"}, input: 100, read: 300, creation: 50, wantMode: CacheInputModeSeparate, wantInput: 100, wantTotal: 450, wantRead: 300},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeCacheAccounting(tt.context, tt.input, tt.cached, 0, tt.read, tt.creation)
			if got.Mode != tt.wantMode || got.UncachedInputTokens != tt.wantInput || got.TotalInputTokens != tt.wantTotal || got.CacheReadTokens != tt.wantRead {
				t.Fatalf("accounting = %+v, want mode=%s input=%d total=%d read=%d", got, tt.wantMode, tt.wantInput, tt.wantTotal, tt.wantRead)
			}
		})
	}
}

func TestInferCacheInputModeUsesStrictFieldPriority(t *testing.T) {
	tests := []struct {
		name    string
		context CacheInputContext
		want    string
	}{
		{name: "explicit wins", context: CacheInputContext{ExplicitMode: CacheInputModeSeparate, ExecutorType: "OpenAICompatExecutor"}, want: CacheInputModeSeparate},
		{name: "explicit devin wins over claude executor", context: CacheInputContext{ExplicitMode: CacheInputModeReadIncludedCreationSeparate, ExecutorType: "ClaudeExecutor"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "explicit included wins over devin executor", context: CacheInputContext{ExplicitMode: CacheInputModeIncluded, ExecutorType: "DevinExecutor"}, want: CacheInputModeIncluded},
		{name: "invalid explicit is ignored", context: CacheInputContext{ExplicitMode: "legacy", ExecutorType: "XAIExecutor"}, want: CacheInputModeIncluded},
		{name: "devin executor standalone", context: CacheInputContext{ExecutorType: "DevinExecutor"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "devin executor beats claude alias", context: CacheInputContext{ExecutorType: "DevinExecutor", ResolvedModel: "claude-fable-5-1"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "executor contains devin does not match DevinExecutor", context: CacheInputContext{ExecutorType: "SomeDevinLikeExecutor", ResolvedModel: "claude-fable-5-1"}, want: CacheInputModeSeparate},
		{name: "executor contains devin falls back to model", context: CacheInputContext{ExecutorType: "SomeDevinLikeExecutor", ResolvedModel: "gpt-5"}, want: CacheInputModeIncluded},
		{name: "devin provider beats claude alias", context: CacheInputContext{Provider: "devin", RequestedModel: "claude-fable-5-1"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "devin provider prefix", context: CacheInputContext{Provider: "devin/custom"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "devin snapshot beats claude alias", context: CacheInputContext{ProviderSnapshot: "devin", DisplayModel: "claude-fable-5-1"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "devin exact model", context: CacheInputContext{ResolvedModel: "devin"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "devin swe-2 model", context: CacheInputContext{ResolvedModel: "devin/swe-2"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "devin claude hybrid model", context: CacheInputContext{ResolvedModel: "devin/claude-3-7-sonnet"}, want: CacheInputModeReadIncludedCreationSeparate},
		{name: "openai compat executor beats claude alias", context: CacheInputContext{ExecutorType: "OpenAICompatExecutor", ResolvedModel: "claude-sonnet-4"}, want: CacheInputModeIncluded},
		{name: "claude executor beats grok alias", context: CacheInputContext{ExecutorType: "ClaudeExecutor", ResolvedModel: "grok-4"}, want: CacheInputModeSeparate},
		{name: "claude executor beats kimi alias", context: CacheInputContext{ExecutorType: "ClaudeExecutor", RequestedModel: "kimi-k2"}, want: CacheInputModeSeparate},
		{name: "xai executor beats claude alias", context: CacheInputContext{ExecutorType: "XAIWebsocketsExecutor", DisplayModel: "claude-alias"}, want: CacheInputModeIncluded},
		{name: "provider beats snapshot", context: CacheInputContext{Provider: "anthropic", ProviderSnapshot: "openai"}, want: CacheInputModeSeparate},
		{name: "snapshot beats model", context: CacheInputContext{ProviderSnapshot: "moonshot", ResolvedModel: "claude-sonnet"}, want: CacheInputModeIncluded},
		{name: "resolved beats requested", context: CacheInputContext{ResolvedModel: "claude-sonnet", RequestedModel: "gpt-5"}, want: CacheInputModeSeparate},
		{name: "requested beats display", context: CacheInputContext{RequestedModel: "grok-4", DisplayModel: "claude-sonnet"}, want: CacheInputModeIncluded},
		{name: "xai model fallback", context: CacheInputContext{DisplayModel: "grok-4"}, want: CacheInputModeIncluded},
		{name: "kimi model fallback", context: CacheInputContext{DisplayModel: "moonshot/kimi-k2"}, want: CacheInputModeIncluded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := InferCacheInputMode(tt.context, 10, 0); got != tt.want {
				t.Fatalf("mode = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRawCacheAccountingHintsFromJSON(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantMode  string
		wantTotal int64
		hasTotal  bool
	}{
		{name: "tokens snake case", raw: `{"tokens":{"cache_input_mode":"included_in_input","total_tokens":123}}`, wantMode: CacheInputModeIncluded, wantTotal: 123, hasTotal: true},
		{name: "usage camel case", raw: `{"usage":{"cacheInputMode":"separate_from_input","totalTokens":"456"}}`, wantMode: CacheInputModeSeparate, wantTotal: 456, hasTotal: true},
		{name: "devin mixed mode", raw: `{"tokens":{"cache_input_mode":"read_included_creation_separate","total_tokens":789}}`, wantMode: CacheInputModeReadIncludedCreationSeparate, wantTotal: 789, hasTotal: true},
		{name: "legacy detail wrapper", raw: `{"detail":{"tokens":{"cache_input_mode":"included_in_input","total_tokens":789}}}`, wantMode: CacheInputModeIncluded, wantTotal: 789, hasTotal: true},
		{name: "nested raw json", raw: `{"raw_json":"{\"tokens\":{\"cache_input_mode\":\"separate_from_input\",\"total_tokens\":321}}"}`, wantMode: CacheInputModeSeparate, wantTotal: 321, hasTotal: true},
		{name: "invalid values", raw: `{"cache_input_mode":"legacy","total_tokens":0}`, wantMode: "", hasTotal: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RawCacheAccountingHintsFromJSON(tt.raw)
			if got.ExplicitMode != tt.wantMode || got.ExplicitTotal != tt.wantTotal || got.HasExplicitTotal != tt.hasTotal || !got.ValidPayload {
				t.Fatalf("hints = %+v, want mode=%q total=%d hasTotal=%v", got, tt.wantMode, tt.wantTotal, tt.hasTotal)
			}
		})
	}
}

func TestNormalizeRawPrefersResolvedModelOverRequestedAndDisplayAliases(t *testing.T) {
	event, err := NormalizeRaw([]byte(`{
		"timestamp":"2026-07-15T00:00:00Z",
		"alias":"gpt-5-alias",
		"model":"grok-display",
		"resolved_model":"claude-sonnet-4",
		"tokens":{"input_tokens":100,"cache_read_tokens":20}
	}`))
	if err != nil {
		t.Fatalf("normalize raw: %v", err)
	}
	if event.ResolvedModel != "claude-sonnet-4" || event.RequestedModel != "gpt-5-alias" || event.Model != "gpt-5-alias" {
		t.Fatalf("models = resolved:%q requested:%q display:%q", event.ResolvedModel, event.RequestedModel, event.Model)
	}
	if event.AnalyticsModel != "gpt-5-alias" {
		t.Fatalf("analytics model = %q", event.AnalyticsModel)
	}
	if event.CacheInputMode != CacheInputModeSeparate || event.NormalizedTotalInputTokens != 120 {
		t.Fatalf("accounting = mode:%q total:%d", event.CacheInputMode, event.NormalizedTotalInputTokens)
	}
}

func TestNormalizeRawPreservesRequestedModelWhileCanonicalizingReasoningSuffix(t *testing.T) {
	event, err := NormalizeRaw([]byte(`{
		"timestamp":"2026-08-12T00:00:00Z",
		"alias":"deepseek-v4-flash(max)",
		"model":"deepseek-v4-flash",
		"reasoning_effort":"max"
	}`))
	if err != nil {
		t.Fatalf("NormalizeRaw: %v", err)
	}
	if event.Model != "deepseek-v4-flash(max)" || event.RequestedModel != "deepseek-v4-flash(max)" {
		t.Fatalf("requested models = model:%q requested:%q", event.Model, event.RequestedModel)
	}
	if event.AnalyticsModel != "deepseek-v4-flash" {
		t.Fatalf("analytics model = %q", event.AnalyticsModel)
	}
	if event.ResolvedModel != "deepseek-v4-flash" || event.ReasoningEffort != "max" {
		t.Fatalf("resolved/effort = %q/%q", event.ResolvedModel, event.ReasoningEffort)
	}
	wantHash := event.EventHash
	event.AnalyticsModel = "different-derived-value"
	if got := buildEventHash(event); got != wantHash {
		t.Fatalf("derived analytics model changed event hash: got %q want %q", got, wantHash)
	}
}

func TestCacheHitRateFromTotalsClampsMalformedData(t *testing.T) {
	if got := CacheHitRateFromTotals(1_500, 1_000); got != 1 {
		t.Fatalf("cache hit rate = %v, want 1", got)
	}
}

func TestIsLongContextInputBoundary(t *testing.T) {
	if IsLongContextInput(272_000) {
		t.Fatal("272000 input tokens should use standard pricing")
	}
	if !IsLongContextInput(272_001) {
		t.Fatal("272001 input tokens should use long-context pricing")
	}
}

func TestSafeRawJSONPreservesAuthIDWhileRedactingAPIKey(t *testing.T) {
	raw := `{
		"api_key": "sk-proj-super-secret-key-12345",
		"auth_id": "cpa-auth-target-id-42",
		"authId": "cpa-auth-target-id-42",
		"authorization": "Bearer secret-token-abcdef",
		"model": "gpt-4",
		"detail": {
			"api_key": "sk-nested-key",
			"auth_id": "cpa-auth-target-id-42"
		}
	}`

	sanitized := SafeRawJSON(raw)

	if strings.Contains(sanitized, "sk-proj-super-secret-key-12345") || strings.Contains(sanitized, "secret-token-abcdef") || strings.Contains(sanitized, "sk-nested-key") {
		t.Fatalf("SafeRawJSON leaked secret raw keys: %s", sanitized)
	}
	if !strings.Contains(sanitized, "[redacted]") {
		t.Fatalf("SafeRawJSON did not redact secret fields: %s", sanitized)
	}
	if !strings.Contains(sanitized, `"cpa-auth-target-id-42"`) {
		t.Fatalf("SafeRawJSON failed to preserve CPA Auth.ID for shadow projection: %s", sanitized)
	}
}

func TestNormalizeRawParsesRequestMetadataFields(t *testing.T) {
	raw := []byte(`{
		"timestamp":"2026-08-12T00:00:00Z",
		"model":"gpt-4o",
		"response_model":"gpt-4o-mini",
		"session_id":"sess-12345",
		"parent_session_id":"parent-67890",
		"access_token_sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"generate":true,
		"stream":false
	}`)
	event, err := NormalizeRaw(raw)
	if err != nil {
		t.Fatalf("NormalizeRaw failed: %v", err)
	}
	if event.ResponseModel != "gpt-4o-mini" {
		t.Errorf("ResponseModel = %q, want %q", event.ResponseModel, "gpt-4o-mini")
	}
	if event.SessionID != "sess-12345" {
		t.Errorf("SessionID = %q, want %q", event.SessionID, "sess-12345")
	}
	if event.ParentSessionID != "parent-67890" {
		t.Errorf("ParentSessionID = %q, want %q", event.ParentSessionID, "parent-67890")
	}
	if event.AccessTokenSHA256 != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Errorf("AccessTokenSHA256 = %q", event.AccessTokenSHA256)
	}
	if event.Generate == nil || *event.Generate != true {
		t.Errorf("Generate = %v, want true", event.Generate)
	}
	if event.Stream == nil || *event.Stream != false {
		t.Errorf("Stream = %v, want false", event.Stream)
	}

	payload := BuildPayload([]Event{event})
	api := payload.APIs[event.Endpoint]
	if api == nil || api.Models[event.Model] == nil || len(api.Models[event.Model].Details) != 1 {
		t.Fatalf("BuildPayload did not generate detail: %+v", payload)
	}
	detail := api.Models[event.Model].Details[0]
	if detail.ResponseModel != "gpt-4o-mini" ||
		detail.SessionID != "sess-12345" ||
		detail.ParentSessionID != "parent-67890" ||
		detail.AccessTokenSHA256 != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" ||
		detail.Generate == nil || *detail.Generate != true ||
		detail.Stream == nil || *detail.Stream != false {
		t.Fatalf("BuildPayload did not preserve request metadata: %+v", detail)
	}
}

func TestNormalizeRawLegacyPayloadLeavesMetadataFieldsNil(t *testing.T) {
	raw := []byte(`{
		"timestamp":"2026-08-12T00:00:00Z",
		"model":"gpt-4o"
	}`)
	event, err := NormalizeRaw(raw)
	if err != nil {
		t.Fatalf("NormalizeRaw failed: %v", err)
	}
	if event.ResponseModel != "" {
		t.Errorf("ResponseModel = %q, want empty", event.ResponseModel)
	}
	if event.SessionID != "" || event.ParentSessionID != "" || event.AccessTokenSHA256 != "" {
		t.Errorf("session fields not empty: %+v", event)
	}
	if event.Generate != nil {
		t.Errorf("Generate = %v, want nil for legacy payload", event.Generate)
	}
	if event.Stream != nil {
		t.Errorf("Stream = %v, want nil for legacy payload", event.Stream)
	}
}

func TestNormalizeRawRequestMetadataDoesNotAffectEventHash(t *testing.T) {
	baseRaw := []byte(`{
		"timestamp":"2026-08-12T00:00:00Z",
		"model":"gpt-4o",
		"tokens":10
	}`)
	withMetaRaw := []byte(`{
		"timestamp":"2026-08-12T00:00:00Z",
		"model":"gpt-4o",
		"tokens":10,
		"response_model":"gpt-4o-mini",
		"session_id":"sess-999",
		"parent_session_id":"parent-888",
		"access_token_sha256":"hash-777",
		"generate":false,
		"stream":true
	}`)

	evBase, err := NormalizeRaw(baseRaw)
	if err != nil {
		t.Fatalf("NormalizeRaw base: %v", err)
	}
	evMeta, err := NormalizeRaw(withMetaRaw)
	if err != nil {
		t.Fatalf("NormalizeRaw withMeta: %v", err)
	}

	if evBase.EventHash != evMeta.EventHash {
		t.Fatalf("EventHash mismatch: base=%q meta=%q; metadata must not alter event hash", evBase.EventHash, evMeta.EventHash)
	}
}

func TestReadOptionalBool(t *testing.T) {
	tests := []struct {
		input any
		want  *bool
	}{
		{nil, nil},
		{true, ptrBool(true)},
		{false, ptrBool(false)},
		{"true", ptrBool(true)},
		{"True", ptrBool(true)},
		{"TRUE", ptrBool(true)},
		{"false", ptrBool(false)},
		{"False", ptrBool(false)},
		{"FALSE", ptrBool(false)},
		{"1", ptrBool(true)},
		{"0", ptrBool(false)},
		{1, ptrBool(true)},
		{0, ptrBool(false)},
		{int64(1), ptrBool(true)},
		{int64(0), ptrBool(false)},
		{float64(1), ptrBool(true)},
		{float64(0), ptrBool(false)},
		{"invalid", nil},
		{42, nil},
	}

	for _, tc := range tests {
		raw := map[string]any{"val": tc.input}
		got := readOptionalBool(raw, "val")
		if tc.want == nil {
			if got != nil {
				t.Errorf("readOptionalBool(%v) = %v, want nil", tc.input, *got)
			}
		} else {
			if got == nil || *got != *tc.want {
				t.Errorf("readOptionalBool(%v) = %v, want %v", tc.input, got, *tc.want)
			}
		}
	}
}

func ptrBool(b bool) *bool {
	return &b
}

func TestNormalizeRawIssue838DevinRegression(t *testing.T) {
	raw := []byte(`{
		"provider": "devin",
		"executor_type": "DevinExecutor",
		"alias": "claude-fable-5-1",
		"tokens": {
			"input_tokens": 229788,
			"output_tokens": 1775,
			"cached_tokens": 228021,
			"cache_read_tokens": 228021,
			"cache_creation_tokens": 0,
			"total_tokens": 231563
		}
	}`)

	event, err := NormalizeRaw(raw)
	if err != nil {
		t.Fatalf("normalize raw: %v", err)
	}

	if event.CacheInputMode != CacheInputModeReadIncludedCreationSeparate {
		t.Errorf("CacheInputMode = %q, want %q", event.CacheInputMode, CacheInputModeReadIncludedCreationSeparate)
	}
	if event.NormalizedUncachedInputTokens != 1767 {
		t.Errorf("NormalizedUncachedInputTokens = %d, want 1767", event.NormalizedUncachedInputTokens)
	}
	if event.NormalizedTotalInputTokens != 229788 {
		t.Errorf("NormalizedTotalInputTokens = %d, want 229788", event.NormalizedTotalInputTokens)
	}
	if event.NormalizedCacheReadTokens != 228021 {
		t.Errorf("NormalizedCacheReadTokens = %d, want 228021", event.NormalizedCacheReadTokens)
	}
	if event.NormalizedCacheCreationTokens != 0 {
		t.Errorf("NormalizedCacheCreationTokens = %d, want 0", event.NormalizedCacheCreationTokens)
	}
	if event.TotalTokens != 231563 {
		t.Errorf("TotalTokens = %d, want 231563", event.TotalTokens)
	}
}

func TestDevinRepositoryRoundTrip(t *testing.T) {
	raw := []byte(`{
		"provider": "devin",
		"executor_type": "DevinExecutor",
		"alias": "claude-fable-5-1",
		"tokens": {
			"input_tokens": 229788,
			"output_tokens": 1775,
			"cached_tokens": 228021,
			"cache_read_tokens": 228021,
			"cache_creation_tokens": 0,
			"total_tokens": 231563
		}
	}`)

	event, err := NormalizeRaw(raw)
	if err != nil {
		t.Fatalf("normalize raw: %v", err)
	}

	// Simulating repository prepareUsageEvent二次归一化:
	// ExplicitMode 使用第一次归一化产生的 event.CacheInputMode
	recalculated := NormalizeCacheAccounting(CacheInputContext{
		ExplicitMode:     event.CacheInputMode,
		ExecutorType:     event.ExecutorType,
		Provider:         event.Provider,
		ProviderSnapshot: event.AuthProviderSnapshot,
		ResolvedModel:    event.ResolvedModel,
		RequestedModel:   event.RequestedModel,
		DisplayModel:     event.Model,
	}, event.InputTokens, event.CachedTokens, event.CacheTokens, event.CacheReadTokens, event.CacheCreationTokens)

	if recalculated.Mode != CacheInputModeReadIncludedCreationSeparate {
		t.Errorf("recalculated Mode = %q, want %q", recalculated.Mode, CacheInputModeReadIncludedCreationSeparate)
	}
	if recalculated.UncachedInputTokens != event.NormalizedUncachedInputTokens {
		t.Errorf("recalculated UncachedInputTokens = %d, want %d", recalculated.UncachedInputTokens, event.NormalizedUncachedInputTokens)
	}
	if recalculated.TotalInputTokens != event.NormalizedTotalInputTokens {
		t.Errorf("recalculated TotalInputTokens = %d, want %d", recalculated.TotalInputTokens, event.NormalizedTotalInputTokens)
	}
	if recalculated.CacheReadTokens != event.NormalizedCacheReadTokens {
		t.Errorf("recalculated CacheReadTokens = %d, want %d", recalculated.CacheReadTokens, event.NormalizedCacheReadTokens)
	}
	if recalculated.CacheCreationTokens != event.NormalizedCacheCreationTokens {
		t.Errorf("recalculated CacheCreationTokens = %d, want %d", recalculated.CacheCreationTokens, event.NormalizedCacheCreationTokens)

	}
}

func TestNormalizeRawUsesCanonicalV2BreakdownForIssue941(t *testing.T) {
	event, err := NormalizeRaw([]byte(`{
		"timestamp":"2026-10-12T00:00:00Z",
		"provider":"workbuddy",
		"executor_type":"executorAdapter",
		"model":"Deepseek-V4.1-Flash",
		"endpoint":"POST /v1/chat/completions",
		"tokens":{
			"input_tokens":233705,
			"output_tokens":1148,
			"reasoning_tokens":458,
			"cached_tokens":232576,
			"cache_read_tokens":232576,
			"cache_creation_tokens":0,
			"total_tokens":234853
		},
		"accounting_version":2,
		"token_breakdown":{
			"schema_version":2,
			"quality":"complete",
			"total_tokens":234853,
			"input":{
				"total_tokens":233705,
				"uncached_tokens":1129,
				"cache_read_tokens":232576,
				"cache_write_tokens":0
			},
			"output":{
				"total_tokens":1148,
				"non_reasoning_tokens":690,
				"reasoning_tokens":458
			},
			"unclassified_tokens":0
		}
	}`))
	if err != nil {
		t.Fatalf("normalize #941 fixture: %v", err)
	}
	if event.CacheInputMode != CacheInputModeIncluded {
		t.Fatalf("cache input mode = %q, want %q", event.CacheInputMode, CacheInputModeIncluded)
	}
	if event.NormalizedUncachedInputTokens != 1129 ||
		event.NormalizedTotalInputTokens != 233705 ||
		event.NormalizedCacheReadTokens != 232576 ||
		event.NormalizedCacheCreationTokens != 0 {
		t.Fatalf("normalized #941 accounting = (%d, %d, %d, %d), want (1129, 233705, 232576, 0)",
			event.NormalizedUncachedInputTokens,
			event.NormalizedTotalInputTokens,
			event.NormalizedCacheReadTokens,
			event.NormalizedCacheCreationTokens,
		)
	}
	if event.TotalTokens != 234853 {
		t.Fatalf("total tokens = %d, want 234853", event.TotalTokens)
	}
	if IsLongContextInput(event.NormalizedTotalInputTokens) {
		t.Fatalf("normalized input %d must stay below the long-context threshold", event.NormalizedTotalInputTokens)
	}
}

func TestNormalizeCacheAccountingWithRawJSONRequiresCanonicalV2Proof(t *testing.T) {
	subset := `{
		"accounting_version":2,
		"token_breakdown":{
			"schema_version":2,
			"quality":"complete",
			"total_tokens":110,
			"input":{"total_tokens":100,"uncached_tokens":20,"cache_read_tokens":80,"cache_write_tokens":0},
			"output":{"total_tokens":10,"non_reasoning_tokens":10,"reasoning_tokens":0},
			"unclassified_tokens":0
		}
	}`
	independent := subset
	mixed := `{
		"accounting_version":2,
		"token_breakdown":{
			"schema_version":2,
			"quality":"complete",
			"total_tokens":135,
			"input":{"total_tokens":125,"uncached_tokens":100,"cache_read_tokens":20,"cache_write_tokens":5},
			"output":{"total_tokens":10,"non_reasoning_tokens":10,"reasoning_tokens":0},
			"unclassified_tokens":0
		}
	}`
	separateReasoning := `{
		"accounting_version":2,
		"token_breakdown":{
			"schema_version":2,
			"quality":"complete",
			"total_tokens":110,
			"input":{"total_tokens":100,"uncached_tokens":20,"cache_read_tokens":80,"cache_write_tokens":0},
			"output":{"total_tokens":10,"non_reasoning_tokens":7,"reasoning_tokens":3},
			"unclassified_tokens":0
		}
	}`

	tests := []struct {
		name         string
		context      CacheInputContext
		raw          string
		input        int64
		output       int64
		reasoning    int64
		total        int64
		cached       int64
		read         int64
		creation     int64
		wantMode     string
		wantUncached int64
		wantTotal    int64
	}{
		{
			name:         "unknown subset maps to included",
			raw:          subset,
			input:        100,
			output:       10,
			total:        110,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeIncluded,
			wantUncached: 20,
			wantTotal:    100,
		},
		{
			name:         "unknown independent maps to separate",
			raw:          independent,
			input:        20,
			output:       10,
			total:        110,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 20,
			wantTotal:    100,
		},
		{
			name:         "unknown read included write separate maps to mixed mode",
			raw:          mixed,
			input:        120,
			output:       10,
			total:        135,
			cached:       25,
			read:         20,
			creation:     5,
			wantMode:     CacheInputModeReadIncludedCreationSeparate,
			wantUncached: 100,
			wantTotal:    125,
		},
		{
			name:         "unknown separate reasoning output is accepted",
			raw:          separateReasoning,
			input:        100,
			output:       7,
			reasoning:    3,
			total:        110,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeIncluded,
			wantUncached: 20,
			wantTotal:    100,
		},
		{
			name:         "unclassified quality fails closed",
			raw:          replaceCacheAccountingTestString(subset, `"quality":"complete"`, `"quality":"unclassified"`),
			input:        100,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    180,
		},
		{
			name:         "future accounting version fails closed",
			raw:          replaceCacheAccountingTestString(subset, `"accounting_version":2`, `"accounting_version":3`),
			input:        100,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    180,
		},
		{
			name:         "missing zero bucket fails closed",
			raw:          replaceCacheAccountingTestString(subset, `,"cache_write_tokens":0`, ""),
			input:        100,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    180,
		},
		{
			name:         "raw cache mismatch fails closed",
			raw:          subset,
			input:        100,
			cached:       79,
			read:         79,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    179,
		},
		{
			name:         "canonical total mismatch fails closed",
			raw:          subset,
			input:        100,
			output:       10,
			total:        111,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    180,
		},
		{
			name:         "canonical output mismatch fails closed",
			raw:          subset,
			input:        100,
			output:       9,
			total:        110,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    180,
		},
		{
			name:         "canonical reasoning mismatch fails closed",
			raw:          subset,
			input:        100,
			output:       10,
			reasoning:    1,
			total:        110,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    180,
		},
		{
			name:         "known executor remains authoritative",
			context:      CacheInputContext{ExecutorType: "openai"},
			raw:          independent,
			input:        20,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeIncluded,
			wantUncached: 0,
			wantTotal:    20,
		},
		{
			name:         "explicit mode remains authoritative",
			context:      CacheInputContext{ExplicitMode: CacheInputModeSeparate},
			raw:          subset,
			input:        100,
			cached:       80,
			read:         80,
			wantMode:     CacheInputModeSeparate,
			wantUncached: 100,
			wantTotal:    180,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := tt.output
			if output == 0 {
				output = 10
			}
			total := tt.total
			if total == 0 {
				total = 110
			}
			got := NormalizeCacheAccountingWithRawJSON(
				tt.context,
				tt.raw,
				tt.input,
				output,
				tt.reasoning,
				total,
				tt.cached,
				0,
				tt.read,
				tt.creation,
			)
			if got.Mode != tt.wantMode ||
				got.UncachedInputTokens != tt.wantUncached ||
				got.TotalInputTokens != tt.wantTotal {
				t.Fatalf("accounting = %+v, want mode=%q uncached=%d total=%d",
					got, tt.wantMode, tt.wantUncached, tt.wantTotal)
			}
		})
	}
}

func replaceCacheAccountingTestString(input, old, replacement string) string {
	if old == "" {
		return input
	}
	for offset := 0; offset+len(old) <= len(input); offset++ {
		if input[offset:offset+len(old)] == old {
			return input[:offset] + replacement + input[offset+len(old):]
		}
	}
	return input
}

func TestImportedDerivedCacheAccountingRequiresMarkedProvenance(t *testing.T) {
	tests := []struct {
		name                    string
		raw                     string
		context                 CacheInputContext
		wantMode                string
		wantUncached, wantTotal int64
	}{
		{"marked mixed", `{"format":"cpamp_usage_export","derived_cache_input_mode":"read_included_creation_separate"}`, CacheInputContext{}, CacheInputModeReadIncludedCreationSeparate, 100, 125},
		{"marked included", `{"format":"cpamp_usage_export","derived_cache_input_mode":"included_in_input"}`, CacheInputContext{}, CacheInputModeIncluded, 95, 120},
		{"marked separate", `{"format":"cpamp_usage_export","derived_cache_input_mode":"separate_from_input"}`, CacheInputContext{}, CacheInputModeSeparate, 120, 145},
		{"unmarked mode ignored", `{"derived_cache_input_mode":"read_included_creation_separate"}`, CacheInputContext{}, CacheInputModeSeparate, 120, 145},
		{"unknown format ignored", `{"format":"unknown","derived_cache_input_mode":"read_included_creation_separate"}`, CacheInputContext{}, CacheInputModeSeparate, 120, 145},
		{"unsupported mode ignored", `{"format":"cpamp_usage_export","derived_cache_input_mode":"future-mode"}`, CacheInputContext{}, CacheInputModeSeparate, 120, 145},
		{"explicit evidence wins", `{"format":"cpamp_usage_export","derived_cache_input_mode":"read_included_creation_separate"}`, CacheInputContext{ExplicitMode: CacheInputModeSeparate}, CacheInputModeSeparate, 120, 145},
		{"known provider wins", `{"format":"cpamp_usage_export","derived_cache_input_mode":"read_included_creation_separate"}`, CacheInputContext{Provider: "openai"}, CacheInputModeIncluded, 95, 120},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hints := RawCacheAccountingHintsFromJSON(tt.raw)
			if hints.ExplicitMode != "" {
				t.Fatalf("imported derived mode became explicit: %q", hints.ExplicitMode)
			}
			got := NormalizeCacheAccountingWithRawJSON(tt.context, tt.raw, 120, 10, 0, 135, 25, 0, 20, 5)
			if got.Mode != tt.wantMode || got.UncachedInputTokens != tt.wantUncached || got.TotalInputTokens != tt.wantTotal {
				t.Fatalf("accounting=%+v, want mode=%s uncached=%d total=%d", got, tt.wantMode, tt.wantUncached, tt.wantTotal)
			}
		})
	}
}

func TestNormalizeCacheAccountingWithRawJSONWeakLabelDoesNotOverrideCanonicalBreakdown(t *testing.T) {
	raw := `{
		"accounting_version": 2,
		"token_breakdown": {
			"schema_version": 2,
			"quality": "complete",
			"unclassified_tokens": 0,
			"total_tokens": 130,
			"input": {
				"total_tokens": 120,
				"uncached_tokens": 95,
				"cache_read_tokens": 20,
				"cache_write_tokens": 5
			},
			"output": {
				"total_tokens": 10,
				"non_reasoning_tokens": 10,
				"reasoning_tokens": 0
			}
		}
	}`

	weakAlias := NormalizeCacheAccountingWithRawJSON(
		CacheInputContext{DisplayModel: "claude-alias"},
		raw, 120, 10, 0, 130, 25, 0, 20, 5,
	)
	if weakAlias.Mode != CacheInputModeIncluded || weakAlias.UncachedInputTokens != 95 || weakAlias.TotalInputTokens != 120 {
		t.Fatalf("weak alias accounting=%+v, want included_in_input uncached=95 total=120", weakAlias)
	}

	strongExecutor := NormalizeCacheAccountingWithRawJSON(
		CacheInputContext{ExecutorType: "claude", DisplayModel: "claude-alias"},
		raw, 120, 10, 0, 130, 25, 0, 20, 5,
	)
	if strongExecutor.Mode != CacheInputModeSeparate || strongExecutor.TotalInputTokens != 145 {
		t.Fatalf("strong executor accounting=%+v, want separate_from_input total=145", strongExecutor)
	}
}

func TestNormalizeRawMissingTotalTokensReasoningSemantics(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantTotal int64
	}{
		{
			name:      "openai does not double count reasoning",
			raw:       `{"model":"gpt-5","provider":"openai","tokens":{"input_tokens":100,"output_tokens":50,"reasoning_tokens":30,"cached_tokens":20}}`,
			wantTotal: 150,
		},
		{
			name:      "anthropic does not double count reasoning",
			raw:       `{"model":"claude-sonnet-4-5","provider":"anthropic","tokens":{"input_tokens":100,"output_tokens":50,"reasoning_tokens":30,"cache_read_tokens":20,"cache_creation_tokens":10}}`,
			wantTotal: 180,
		},
		{
			name:      "gemini adds separate reasoning tokens",
			raw:       `{"model":"gemini-2.5-pro","provider":"gemini","tokens":{"input_tokens":100,"output_tokens":50,"reasoning_tokens":30,"cached_tokens":20}}`,
			wantTotal: 180,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev, err := NormalizeRaw([]byte(tt.raw))
			if err != nil {
				t.Fatalf("NormalizeRaw() error = %v", err)
			}
			if ev.TotalTokens != tt.wantTotal {
				t.Fatalf("TotalTokens = %d, want %d", ev.TotalTokens, tt.wantTotal)
			}
		})
	}
}

func TestNormalizeRawExecutionIDPreventsSameMillisecondHashCollision(t *testing.T) {
	const sharedTS = "2026-12-28T03:15:00.123456789Z"
	base := `{"request_id":"req-shared","timestamp":"` + sharedTS + `","endpoint":"POST /v1/responses","model":"gpt-5","auth_index":"0","failed":true,"latency_ms":0,"tokens":{"input_tokens":0,"output_tokens":0}}`
	legacyEv, err := NormalizeRaw([]byte(base))
	if err != nil {
		t.Fatalf("NormalizeRaw(legacy) error = %v", err)
	}
	if legacyEv.ExecutionID != "" {
		t.Fatalf("legacy ExecutionID = %q, want empty", legacyEv.ExecutionID)
	}
	// Independently verify exact historical SHA-256 formula for legacy payloads without execution_id.
	legacyCanonical := "req-shared|" + legacyEv.Timestamp + "|POST /v1/responses|gpt-5|0||0|0|0|0|true|0"
	sum := sha256.Sum256([]byte(legacyCanonical))
	wantLegacyHash := hex.EncodeToString(sum[:])
	if legacyEv.EventHash != wantLegacyHash {
		t.Fatalf("legacy EventHash = %q, want independent golden %q (canonical=%q)", legacyEv.EventHash, wantLegacyHash, legacyCanonical)
	}

	// Identical timestamp string + identical request_id + zero tokens/latency:
	// without execution_id these two events would produce the exact same hash.
	attempt1Raw := `{"request_id":"req-shared","execution_id":"exec-uuid-1","timestamp":"` + sharedTS + `","endpoint":"POST /v1/responses","model":"gpt-5","auth_index":"0","failed":true,"latency_ms":0,"tokens":{"input_tokens":0,"output_tokens":0}}`
	attempt2Raw := `{"request_id":"req-shared","execution_id":"exec-uuid-2","timestamp":"` + sharedTS + `","endpoint":"POST /v1/responses","model":"gpt-5","auth_index":"0","failed":true,"latency_ms":0,"tokens":{"input_tokens":0,"output_tokens":0}}`
	ev1, err := NormalizeRaw([]byte(attempt1Raw))
	if err != nil {
		t.Fatalf("NormalizeRaw(attempt1) error = %v", err)
	}
	ev2, err := NormalizeRaw([]byte(attempt2Raw))
	if err != nil {
		t.Fatalf("NormalizeRaw(attempt2) error = %v", err)
	}
	if ev1.Timestamp != ev2.Timestamp || ev1.TimestampMS != ev2.TimestampMS {
		t.Fatalf("expected identical timestamps, got (%q,%d) vs (%q,%d)", ev1.Timestamp, ev1.TimestampMS, ev2.Timestamp, ev2.TimestampMS)
	}
	if ev1.EventHash == ev2.EventHash {
		t.Fatalf("identical-timestamp distinct execution_id collided on EventHash %q", ev1.EventHash)
	}

	// Empty request_id with identical timestamp string and distinct camelCase executionId.
	emptyReq1, err := NormalizeRaw([]byte(`{"executionId":"exec-camel-1","timestamp":"` + sharedTS + `","model":"gpt-5","tokens":{"input_tokens":10,"output_tokens":5}}`))
	if err != nil {
		t.Fatalf("NormalizeRaw(emptyReq1) error = %v", err)
	}
	emptyReq2, err := NormalizeRaw([]byte(`{"executionId":"exec-camel-2","timestamp":"` + sharedTS + `","model":"gpt-5","tokens":{"input_tokens":10,"output_tokens":5}}`))
	if err != nil {
		t.Fatalf("NormalizeRaw(emptyReq2) error = %v", err)
	}
	if emptyReq1.EventHash == emptyReq2.EventHash {
		t.Fatalf("empty request_id with identical timestamp and distinct executionId collided on EventHash %q", emptyReq1.EventHash)
	}
}
