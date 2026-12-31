package usage

import (
	"testing"
)

func TestParseImportPayloadJSONLDerivedTotalReasoningSemantics(t *testing.T) {
	jsonl := "" +
		`{"timestamp":"2026-12-20T00:00:01Z","model":"claude-sonnet-4-5","provider":"anthropic","input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"cache_creation_tokens":0}` + "\n" +
		`{"timestamp":"2026-12-20T00:00:02Z","model":"gpt-5","provider":"openai","input_tokens":100,"output_tokens":40,"reasoning_tokens":10,"cached_tokens":20}` + "\n" +
		`{"timestamp":"2026-12-20T00:00:03Z","model":"gemini-2.5-pro","provider":"gemini","input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}` + "\n" +
		`{"timestamp":"2026-12-20T00:00:04Z","model":"custom-thinking-alias","auth_type":"aistudio","input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}` + "\n"

	parsed, err := ParseImportPayload([]byte(jsonl))
	if err != nil {
		t.Fatalf("ParseImportPayload JSONL: %v", err)
	}
	if len(parsed.Events) != 4 {
		t.Fatalf("len(events) = %d, want 4", len(parsed.Events))
	}

	// Claude separate input: normalized input = 80+20 = 100, output = 40 (includes reasoning 10) -> total = 140
	if parsed.Events[0].TotalTokens != 140 {
		t.Fatalf("claude JSONL total = %d, want 140 (must not double-count reasoning)", parsed.Events[0].TotalTokens)
	}
	// OpenAI included input: normalized input = 100, output = 40 (includes reasoning 10) -> total = 140
	if parsed.Events[1].TotalTokens != 140 {
		t.Fatalf("openai JSONL total = %d, want 140 (must not double-count reasoning)", parsed.Events[1].TotalTokens)
	}
	// Gemini separate reasoning: normalized input = 100, output = 30 + reasoning = 10 -> total = 140
	if parsed.Events[2].TotalTokens != 140 {
		t.Fatalf("gemini JSONL total = %d, want 140 (must include separate thoughts)", parsed.Events[2].TotalTokens)
	}
	// Custom alias with auth_type=aistudio: separate reasoning -> total = 140
	if parsed.Events[3].TotalTokens != 140 {
		t.Fatalf("aistudio auth_type JSONL total = %d, want 140 (must use auth_type for separate reasoning)", parsed.Events[3].TotalTokens)
	}
}

func TestParseImportPayloadExportedJSONLDerivedTotalAndCanonicalBreakdown(t *testing.T) {
	// Exported JSONL records carry event_hash so they execute eventFromExportedRecord
	// rather than falling back to NormalizeRaw.
	jsonl := "" +
		`{"event_hash":"0000000000000000000000000000000000000000000000000000000000000001","timestamp_ms":1778000001000,"timestamp":"2026-12-20T00:00:01Z","model":"claude-sonnet-4-5","provider":"anthropic","input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"cache_creation_tokens":0}` + "\n" +
		`{"event_hash":"0000000000000000000000000000000000000000000000000000000000000002","timestamp_ms":1778000002000,"timestamp":"2026-12-20T00:00:02Z","model":"gpt-5","provider":"openai","input_tokens":100,"output_tokens":40,"reasoning_tokens":10,"cached_tokens":20}` + "\n" +
		`{"event_hash":"0000000000000000000000000000000000000000000000000000000000000003","timestamp_ms":1778000003000,"timestamp":"2026-12-20T00:00:03Z","model":"gemini-2.5-pro","provider":"gemini","input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}` + "\n" +
		`{"event_hash":"0000000000000000000000000000000000000000000000000000000000000004","timestamp_ms":1778000004000,"timestamp":"2026-12-20T00:00:04Z","model":"custom-thinking-alias","auth_type":"aistudio","input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}` + "\n" +
		`{"event_hash":"0000000000000000000000000000000000000000000000000000000000000005","timestamp_ms":1778000005000,"timestamp":"2026-12-20T00:00:05Z","model":"claude-sonnet-4-5","provider":"anthropic","input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":155}` + "\n" +
		`{"event_hash":"0000000000000000000000000000000000000000000000000000000000000006","timestamp_ms":1778000006000,"timestamp":"2026-12-20T00:00:06Z","model":"claude-sonnet-4-5","provider":"anthropic","input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"raw_json":"{\"tokens\":{\"total_tokens\":165}}"}` + "\n"

	parsed, err := ParseImportPayload([]byte(jsonl))
	if err != nil {
		t.Fatalf("ParseImportPayload exported JSONL: %v", err)
	}
	if len(parsed.Events) != 6 {
		t.Fatalf("len(events) = %d, want 6", len(parsed.Events))
	}

	if parsed.Events[0].EventHash != "0000000000000000000000000000000000000000000000000000000000000001" || parsed.Events[0].TotalTokens != 140 {
		t.Fatalf("exported claude = (hash=%q, total=%d), want total 140", parsed.Events[0].EventHash, parsed.Events[0].TotalTokens)
	}
	if parsed.Events[1].TotalTokens != 140 {
		t.Fatalf("exported openai total = %d, want 140", parsed.Events[1].TotalTokens)
	}
	if parsed.Events[2].TotalTokens != 140 {
		t.Fatalf("exported gemini total = %d, want 140", parsed.Events[2].TotalTokens)
	}
	if parsed.Events[3].TotalTokens != 140 || parsed.Events[3].AuthType != "aistudio" {
		t.Fatalf("exported aistudio alias = (authType=%q, total=%d), want (aistudio, 140)", parsed.Events[3].AuthType, parsed.Events[3].TotalTokens)
	}
	if parsed.Events[4].TotalTokens != 155 {
		t.Fatalf("exported explicit total = %d, want 155", parsed.Events[4].TotalTokens)
	}
	if parsed.Events[5].TotalTokens != 165 {
		t.Fatalf("exported nested raw explicit total = %d, want 165", parsed.Events[5].TotalTokens)
	}
}

func TestParseImportPayloadExportedJSONLAuthOnlyGeminiFineGrainedCacheReadParity(t *testing.T) {
	// M7: exported JSONL with event_hash, model=custom-alias, auth_type=gemini,
	// fine-grained cache_read_tokens=20 (no provider/explicit mode/total) must match
	// raw/legacy/Web: included_in_input, I=100, U=80, T=140.
	jsonl := `{"event_hash":"0000000000000000000000000000000000000000000000000000000000000007","timestamp_ms":1778000007000,"timestamp":"2026-12-20T00:00:07Z","model":"custom-alias","auth_type":"gemini","input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cache_read_tokens":20}` + "\n"
	parsed, err := ParseImportPayload([]byte(jsonl))
	if err != nil {
		t.Fatalf("ParseImportPayload exported auth_type=gemini: %v", err)
	}
	if len(parsed.Events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(parsed.Events))
	}
	ev := parsed.Events[0]
	if ev.CacheInputMode != CacheInputModeIncluded ||
		ev.NormalizedUncachedInputTokens != 80 ||
		ev.NormalizedTotalInputTokens != 100 ||
		ev.TotalTokens != 140 {
		t.Fatalf("exported auth_type=gemini = (mode=%q, U=%d, I=%d, T=%d), want (included_in_input, 80, 100, 140)",
			ev.CacheInputMode, ev.NormalizedUncachedInputTokens, ev.NormalizedTotalInputTokens, ev.TotalTokens)
	}
}

func TestParseImportPayloadExportedJSONLNestedExplicitTotalAndCanonicalBreakdown(t *testing.T) {
	// Low #3: exported JSONL omitting top-level total_tokens while nested raw_json provides
	// both tokens.total_tokens=140 and canonical v2 token_breakdown must resolve included_in_input
	// immediately at ParseImportPayload time (matching prepareUsageEvent).
	jsonl := `{"event_hash":"0000000000000000000000000000000000000000000000000000000000000008","timestamp_ms":1778000008000,"timestamp":"2026-12-20T00:00:08Z","model":"claude-alias","input_tokens":100,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"raw_json":"{\"tokens\":{\"total_tokens\":140},\"accounting_version\":2,\"token_breakdown\":{\"schema_version\":2,\"quality\":\"complete\",\"unclassified_tokens\":0,\"total_tokens\":140,\"input\":{\"total_tokens\":100,\"uncached_tokens\":80,\"cache_read_tokens\":20,\"cache_write_tokens\":0},\"output\":{\"total_tokens\":40,\"non_reasoning_tokens\":30,\"reasoning_tokens\":10}}}"}` + "\n"
	parsed, err := ParseImportPayload([]byte(jsonl))
	if err != nil {
		t.Fatalf("ParseImportPayload exported nested total+breakdown: %v", err)
	}
	if len(parsed.Events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(parsed.Events))
	}
	ev := parsed.Events[0]
	if ev.CacheInputMode != CacheInputModeIncluded ||
		ev.NormalizedUncachedInputTokens != 80 ||
		ev.NormalizedTotalInputTokens != 100 ||
		ev.TotalTokens != 140 {
		t.Fatalf("exported nested total+breakdown = (mode=%q, U=%d, I=%d, T=%d), want (included_in_input, 80, 100, 140)",
			ev.CacheInputMode, ev.NormalizedUncachedInputTokens, ev.NormalizedTotalInputTokens, ev.TotalTokens)
	}
}

func TestParseImportPayloadLegacyUsageDetailDerivedTotalReasoningSemantics(t *testing.T) {
	payload := `{
		"usage": {
			"apis": {
				"POST /v1/messages": {
					"models": {
						"claude-sonnet-4-5": {
							"details": [
								{
									"timestamp": "2026-12-20T01:00:01Z",
									"provider": "anthropic",
									"tokens": {
										"input_tokens": 80,
										"output_tokens": 40,
										"reasoning_tokens": 10,
										"cache_read_tokens": 20
									}
								}
							]
						}
					}
				},
				"POST /v1beta/models:generateContent": {
					"models": {
						"gemini-2.5-pro": {
							"details": [
								{
									"timestamp": "2026-12-20T01:00:02Z",
									"provider": "gemini",
									"tokens": {
										"input_tokens": 100,
										"output_tokens": 30,
										"reasoning_tokens": 10,
										"cached_tokens": 20
									}
								}
							]
						},
						"custom-alias": {
							"details": [
								{
									"timestamp": "2026-12-20T01:00:03Z",
									"auth_type": "gemini",
									"tokens": {
										"input_tokens": 100,
										"output_tokens": 30,
										"reasoning_tokens": 10,
										"cached_tokens": 20
									}
								}
							]
						}
					}
				}
			}
		}
	}`

	parsed, err := ParseImportPayload([]byte(payload))
	if err != nil {
		t.Fatalf("ParseImportPayload legacy: %v", err)
	}
	if len(parsed.Events) != 3 {
		t.Fatalf("len(events) = %d, want 3", len(parsed.Events))
	}

	byModel := map[string]Event{}
	for _, ev := range parsed.Events {
		byModel[ev.Model] = ev
	}
	if got := byModel["claude-sonnet-4-5"].TotalTokens; got != 140 {
		t.Fatalf("legacy claude total = %d, want 140", got)
	}
	if got := byModel["gemini-2.5-pro"].TotalTokens; got != 140 {
		t.Fatalf("legacy gemini total = %d, want 140", got)
	}
	if got := byModel["custom-alias"].TotalTokens; got != 140 {
		t.Fatalf("legacy custom-alias (auth_type=gemini) total = %d, want 140", got)
	}
}

func TestReasoningTokensSeparateFromOutputAuthTypeParity(t *testing.T) {
	tests := []struct {
		name string
		ctx  CacheInputContext
		want bool
	}{
		{name: "gemini model", ctx: CacheInputContext{DisplayModel: "gemini-2.5-pro"}, want: true},
		{name: "auth_type gemini", ctx: CacheInputContext{DisplayModel: "my-alias", AuthType: "gemini"}, want: true},
		{name: "auth_type aistudio", ctx: CacheInputContext{DisplayModel: "my-alias", AuthType: "aistudio"}, want: true},
		{name: "auth_type ai_studio", ctx: CacheInputContext{DisplayModel: "my-alias", AuthType: "ai_studio"}, want: true},
		{name: "auth_type ai-studio", ctx: CacheInputContext{DisplayModel: "my-alias", AuthType: "ai-studio"}, want: true},
		{name: "claude beats gemini auth_type", ctx: CacheInputContext{DisplayModel: "claude-sonnet-4-5", AuthType: "gemini"}, want: false},
		{name: "gpt-5 beats gemini auth_type", ctx: CacheInputContext{DisplayModel: "gpt-5", AuthType: "gemini"}, want: false},
		{name: "o3 beats gemini auth_type", ctx: CacheInputContext{DisplayModel: "o3", AuthType: "gemini"}, want: false},
		{name: "codex beats gemini auth_type", ctx: CacheInputContext{DisplayModel: "codex-mini", AuthType: "gemini"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReasoningTokensSeparateFromOutput(tt.ctx); got != tt.want {
				t.Fatalf("ReasoningTokensSeparateFromOutput(%+v) = %v, want %v", tt.ctx, got, tt.want)
			}
		})
	}
}

func TestParseImportPayloadLegacyUsageDetailCanonicalV2BreakdownParity(t *testing.T) {
	payload := `{
		"usage": {
			"apis": {
				"POST /v1/chat/completions": {
					"models": {
						"claude-alias": {
							"details": [
								{
									"timestamp": "2026-12-20T02:00:01Z",
									"tokens": {
										"input_tokens": 100,
										"output_tokens": 40,
										"reasoning_tokens": 10,
										"cache_read_tokens": 20,
										"total_tokens": 140
									},
									"accounting_version": 2,
									"token_breakdown": {
										"schema_version": 2,
										"quality": "complete",
										"unclassified_tokens": 0,
										"total_tokens": 140,
										"input": {"total_tokens": 100, "uncached_tokens": 80, "cache_read_tokens": 20, "cache_write_tokens": 0},
										"output": {"total_tokens": 40, "non_reasoning_tokens": 30, "reasoning_tokens": 10}
									}
								}
							]
						}
					}
				}
			}
		}
	}`
	parsed, err := ParseImportPayload([]byte(payload))
	if err != nil {
		t.Fatalf("ParseImportPayload legacy TA-C04: %v", err)
	}
	if len(parsed.Events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(parsed.Events))
	}
	ev := parsed.Events[0]
	if ev.CacheInputMode != CacheInputModeIncluded || ev.NormalizedUncachedInputTokens != 80 || ev.NormalizedTotalInputTokens != 100 || ev.TotalTokens != 140 {
		t.Fatalf("legacy TA-C04 event = (mode=%q, U=%d, I=%d, T=%d), want (included_in_input, 80, 100, 140)",
			ev.CacheInputMode, ev.NormalizedUncachedInputTokens, ev.NormalizedTotalInputTokens, ev.TotalTokens)
	}
}

func TestParseImportPayloadLegacyUsageDetailInvalidOuterFallsBackToNestedRawJSON(t *testing.T) {
	nestedCanonical := `{"accounting_version":2,"token_breakdown":{"schema_version":2,"quality":"complete","unclassified_tokens":0,"total_tokens":140,"input":{"total_tokens":100,"uncached_tokens":80,"cache_read_tokens":20,"cache_write_tokens":0},"output":{"total_tokens":40,"non_reasoning_tokens":30,"reasoning_tokens":10}}}`
	payload := `{
		"usage": {
			"apis": {
				"POST /v1/chat/completions": {
					"models": {
						"claude-alias": {
							"details": [
								{
									"timestamp": "2026-12-20T02:00:02Z",
									"tokens": {
										"input_tokens": 100,
										"output_tokens": 40,
										"reasoning_tokens": 10,
										"cache_read_tokens": 20,
										"total_tokens": 140
									},
									"token_breakdown": null,
									"raw_json": ` + `"` + `{\"accounting_version\":2,\"token_breakdown\":{\"schema_version\":2,\"quality\":\"complete\",\"unclassified_tokens\":0,\"total_tokens\":140,\"input\":{\"total_tokens\":100,\"uncached_tokens\":80,\"cache_read_tokens\":20,\"cache_write_tokens\":0},\"output\":{\"total_tokens\":40,\"non_reasoning_tokens\":30,\"reasoning_tokens\":10}}}` + `"
								}
							]
						}
					}
				}
			}
		}
	}`
	_ = nestedCanonical
	parsed, err := ParseImportPayload([]byte(payload))
	if err != nil {
		t.Fatalf("ParseImportPayload legacy invalid outer fallback: %v", err)
	}
	if len(parsed.Events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(parsed.Events))
	}
	ev := parsed.Events[0]
	if ev.CacheInputMode != CacheInputModeIncluded || ev.NormalizedUncachedInputTokens != 80 || ev.NormalizedTotalInputTokens != 100 || ev.TotalTokens != 140 {
		t.Fatalf("legacy invalid outer fallback = (mode=%q, U=%d, I=%d, T=%d), want (included_in_input, 80, 100, 140)",
			ev.CacheInputMode, ev.NormalizedUncachedInputTokens, ev.NormalizedTotalInputTokens, ev.TotalTokens)
	}
}

func TestCanonicalBreakdownRootPrecedenceOverUnrelatedDetailObject(t *testing.T) {
	// M8: root-level canonical v2 TA-C04 record that also contains an unrelated
	// `detail: {}` object must keep root canonical accounting (I=100, U=80) rather
	// than discarding root evidence in favor of `detail`.
	raw := `{
		"model": "claude-alias",
		"detail": {"note": "unrelated metadata"},
		"tokens": {
			"input_tokens": 100,
			"output_tokens": 40,
			"reasoning_tokens": 10,
			"cache_read_tokens": 20,
			"total_tokens": 140
		},
		"accounting_version": 2,
		"token_breakdown": {
			"schema_version": 2,
			"quality": "complete",
			"unclassified_tokens": 0,
			"total_tokens": 140,
			"input": {"total_tokens": 100, "uncached_tokens": 80, "cache_read_tokens": 20, "cache_write_tokens": 0},
			"output": {"total_tokens": 40, "non_reasoning_tokens": 30, "reasoning_tokens": 10}
		}
	}`
	ev, err := NormalizeRaw([]byte(raw))
	if err != nil {
		t.Fatalf("NormalizeRaw root+detail: %v", err)
	}
	if ev.CacheInputMode != CacheInputModeIncluded || ev.NormalizedUncachedInputTokens != 80 || ev.NormalizedTotalInputTokens != 100 {
		t.Fatalf("root+detail = (mode=%q, U=%d, I=%d), want (included_in_input, 80, 100)",
			ev.CacheInputMode, ev.NormalizedUncachedInputTokens, ev.NormalizedTotalInputTokens)
	}

	// Valid outer breakdown takes precedence over a conflicting valid nested breakdown.
	rawOuterVsInner := `{
		"model": "claude-alias",
		"tokens": {
			"input_tokens": 100,
			"output_tokens": 40,
			"reasoning_tokens": 10,
			"cache_read_tokens": 20,
			"total_tokens": 140
		},
		"accounting_version": 2,
		"token_breakdown": {
			"schema_version": 2,
			"quality": "complete",
			"unclassified_tokens": 0,
			"total_tokens": 140,
			"input": {"total_tokens": 100, "uncached_tokens": 80, "cache_read_tokens": 20, "cache_write_tokens": 0},
			"output": {"total_tokens": 40, "non_reasoning_tokens": 30, "reasoning_tokens": 10}
		},
		"raw_json": "{\"accounting_version\":2,\"token_breakdown\":{\"schema_version\":2,\"quality\":\"complete\",\"unclassified_tokens\":0,\"total_tokens\":160,\"input\":{\"total_tokens\":120,\"uncached_tokens\":100,\"cache_read_tokens\":20,\"cache_write_tokens\":0},\"output\":{\"total_tokens\":40,\"non_reasoning_tokens\":30,\"reasoning_tokens\":10}}}"
	}`
	evOuter, err := NormalizeRaw([]byte(rawOuterVsInner))
	if err != nil {
		t.Fatalf("NormalizeRaw outer vs inner: %v", err)
	}
	if evOuter.CacheInputMode != CacheInputModeIncluded || evOuter.NormalizedTotalInputTokens != 100 {
		t.Fatalf("outer vs inner = (mode=%q, I=%d), want (included_in_input, 100)", evOuter.CacheInputMode, evOuter.NormalizedTotalInputTokens)
	}
}

func TestRawCacheAccountingHintsExplicitPositiveTotalAliasParity(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int64
	}{
		{
			name: "tokens nested alias after zero total_tokens",
			raw:  `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":0,"totalTokens":150}}`,
			want: 150,
		},
		{
			name: "usage nested alias after null total_tokens",
			raw:  `{"model":"claude-sonnet-4-5","usage":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":null,"total":130}}`,
			want: 130,
		},
		{
			name: "top-level alias after zero total_tokens",
			raw:  `{"model":"claude-sonnet-4-5","total_tokens":0,"totalTokens":145}`,
			want: 145,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hints := RawCacheAccountingHintsFromJSON(tc.raw)
			if !hints.ValidPayload || !hints.HasExplicitTotal || hints.ExplicitTotal != tc.want {
				t.Fatalf("hints = %+v, want ValidPayload=true HasExplicitTotal=true ExplicitTotal=%d", hints, tc.want)
			}
		})
	}
}
