package upgradebackfill

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestNormalizeUsageEventFieldsHonorsRawExplicitCacheInputMode(t *testing.T) {
	// OpenAI defaults to included_in_input when no explicit mode is present, so
	// carrying cache_input_mode="separate_from_input" in raw_json proves
	// RawCacheAccountingHintsFromJSON ExplicitMode takes precedence.
	row := UsageEventNormalizationInput{
		TimestampMS:    time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC).UnixMilli(),
		Provider:       sql.NullString{String: "openai", Valid: true},
		ExecutorType:   sql.NullString{String: "openai", Valid: true},
		Model:          "gpt-5",
		InputTokens:    100,
		OutputTokens:   50,
		CachedTokens:   40,
		TotalTokens:    190,
		RawJSON:        sql.NullString{String: `{"usage":{"cache_input_mode":"separate_from_input","input_tokens":100,"cached_tokens":40,"output_tokens":50}}`, Valid: true},
		CacheInputMode: sql.NullString{String: usage.CacheInputModeIncluded, Valid: true},
	}

	NormalizeUsageEventFields(&row)

	if !row.CacheInputMode.Valid || row.CacheInputMode.String != usage.CacheInputModeSeparate {
		t.Fatalf("CacheInputMode = %+v, want %q", row.CacheInputMode, usage.CacheInputModeSeparate)
	}
	if !row.NormalizedUncachedInputTokens.Valid || row.NormalizedUncachedInputTokens.Int64 != 100 {
		t.Fatalf("NormalizedUncachedInputTokens = %+v, want 100", row.NormalizedUncachedInputTokens)
	}
	if !row.NormalizedTotalInputTokens.Valid || row.NormalizedTotalInputTokens.Int64 != 140 {
		t.Fatalf("NormalizedTotalInputTokens = %+v, want 140", row.NormalizedTotalInputTokens)
	}
	if !row.NormalizedCacheReadTokens.Valid || row.NormalizedCacheReadTokens.Int64 != 40 {
		t.Fatalf("NormalizedCacheReadTokens = %+v, want 40", row.NormalizedCacheReadTokens)
	}
	if !row.NormalizedCacheCreationTokens.Valid || row.NormalizedCacheCreationTokens.Int64 != 0 {
		t.Fatalf("NormalizedCacheCreationTokens = %+v, want 0", row.NormalizedCacheCreationTokens)
	}
}

func TestNormalizeUsageEventFieldsPreservesPersistedCacheInputModeWhenRawJSONEmpty(t *testing.T) {
	row := UsageEventNormalizationInput{
		TimestampMS:    time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC).UnixMilli(),
		Provider:       sql.NullString{String: "openai", Valid: true},
		ExecutorType:   sql.NullString{String: "openai", Valid: true},
		Model:          "gpt-5",
		InputTokens:    120,
		OutputTokens:   30,
		CachedTokens:   45,
		TotalTokens:    195,
		CacheInputMode: sql.NullString{String: usage.CacheInputModeSeparate, Valid: true},
	}

	NormalizeUsageEventFields(&row)

	if !row.CacheInputMode.Valid || row.CacheInputMode.String != usage.CacheInputModeSeparate {
		t.Fatalf("CacheInputMode = %+v, want %q", row.CacheInputMode, usage.CacheInputModeSeparate)
	}
	if !row.NormalizedUncachedInputTokens.Valid || row.NormalizedUncachedInputTokens.Int64 != 120 {
		t.Fatalf("NormalizedUncachedInputTokens = %+v, want 120", row.NormalizedUncachedInputTokens)
	}
	if !row.NormalizedTotalInputTokens.Valid || row.NormalizedTotalInputTokens.Int64 != 165 {
		t.Fatalf("NormalizedTotalInputTokens = %+v, want 165", row.NormalizedTotalInputTokens)
	}
	if !row.NormalizedCacheReadTokens.Valid || row.NormalizedCacheReadTokens.Int64 != 45 {
		t.Fatalf("NormalizedCacheReadTokens = %+v, want 45", row.NormalizedCacheReadTokens)
	}
}

func TestNormalizeUsageEventFieldsEffectiveServiceTierForCodexFastMode(t *testing.T) {
	// Codex reports default/auto in response_service_tier even when Fast Mode
	// (priority) was requested, so EffectiveServiceTier selects request_service_tier.
	codexRow := UsageEventNormalizationInput{
		TimestampMS:         time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC).UnixMilli(),
		Provider:            sql.NullString{String: "codex", Valid: true},
		ExecutorType:        sql.NullString{String: "codex", Valid: true},
		Model:               "gpt-5-codex",
		ServiceTier:         sql.NullString{String: "default", Valid: true},
		RequestServiceTier:  sql.NullString{String: "priority", Valid: true},
		ResponseServiceTier: sql.NullString{String: "default", Valid: true},
		InputTokens:         100,
		OutputTokens:        25,
		TotalTokens:         125,
	}

	NormalizeUsageEventFields(&codexRow)

	if !codexRow.ServiceTier.Valid || codexRow.ServiceTier.String != "priority" {
		t.Fatalf("codex ServiceTier = %+v, want priority", codexRow.ServiceTier)
	}
	if !codexRow.RequestServiceTier.Valid || codexRow.RequestServiceTier.String != "priority" {
		t.Fatalf("codex RequestServiceTier = %+v, want priority", codexRow.RequestServiceTier)
	}

	// Non-Codex providers continue to prefer response_service_tier.
	openaiRow := UsageEventNormalizationInput{
		TimestampMS:         time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC).UnixMilli(),
		Provider:            sql.NullString{String: "openai", Valid: true},
		ExecutorType:        sql.NullString{String: "openai", Valid: true},
		Model:               "gpt-5",
		ServiceTier:         sql.NullString{String: "auto", Valid: true},
		RequestServiceTier:  sql.NullString{String: "auto", Valid: true},
		ResponseServiceTier: sql.NullString{String: "priority", Valid: true},
		InputTokens:         100,
		OutputTokens:        25,
		TotalTokens:         125,
	}

	NormalizeUsageEventFields(&openaiRow)

	if !openaiRow.ServiceTier.Valid || openaiRow.ServiceTier.String != "priority" {
		t.Fatalf("openai ServiceTier = %+v, want priority", openaiRow.ServiceTier)
	}
}

func TestNormalizeUsageEventFieldsMergesPartialResponseMetadataWithRawHeaders(t *testing.T) {
	baseTS := time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC)
	row := UsageEventNormalizationInput{
		TimestampMS:  baseTS.UnixMilli(),
		Provider:     sql.NullString{String: "codex", Valid: true},
		ExecutorType: sql.NullString{String: "codex", Valid: true},
		Model:        "gpt-5-codex",
		InputTokens:  50,
		OutputTokens: 20,
		TotalTokens:  70,
		ResponseMetadataJSON: sql.NullString{
			String: `{"errors":{"kind":"rate_limit","code":"quota_exceeded"}}`,
			Valid:  true,
		},
		RawJSON: sql.NullString{
			String: `{"response_headers":{"x-request-id":"req-merged-42","x-codex-plan-type":"plus","x-codex-primary-used-percent":"82.5","x-codex-primary-reset-after-seconds":"120"}}`,
			Valid:  true,
		},
	}

	NormalizeUsageEventFields(&row)

	if !row.HeaderErrorKind.Valid || row.HeaderErrorKind.String != "rate_limit" {
		t.Fatalf("HeaderErrorKind = %+v, want rate_limit", row.HeaderErrorKind)
	}
	if !row.HeaderErrorCode.Valid || row.HeaderErrorCode.String != "quota_exceeded" {
		t.Fatalf("HeaderErrorCode = %+v, want quota_exceeded", row.HeaderErrorCode)
	}
	if !row.HeaderTraceID.Valid || row.HeaderTraceID.String != "req-merged-42" {
		t.Fatalf("HeaderTraceID = %+v, want req-merged-42", row.HeaderTraceID)
	}
	if !row.HeaderQuotaPlanType.Valid || row.HeaderQuotaPlanType.String != "plus" {
		t.Fatalf("HeaderQuotaPlanType = %+v, want plus", row.HeaderQuotaPlanType)
	}
	if !row.HeaderQuotaUsedPercent.Valid || row.HeaderQuotaUsedPercent.Float64 != 82.5 {
		t.Fatalf("HeaderQuotaUsedPercent = %+v, want 82.5", row.HeaderQuotaUsedPercent)
	}
	wantRecoverAt := baseTS.Add(120 * time.Second).UnixMilli()
	if !row.HeaderQuotaRecoverAtMS.Valid || row.HeaderQuotaRecoverAtMS.Int64 != wantRecoverAt {
		t.Fatalf("HeaderQuotaRecoverAtMS = %+v, want %d", row.HeaderQuotaRecoverAtMS, wantRecoverAt)
	}
	if !row.ResponseMetadataJSON.Valid {
		t.Fatal("ResponseMetadataJSON should be valid after merge")
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(row.ResponseMetadataJSON.String), &decoded); err != nil {
		t.Fatalf("unmarshal merged ResponseMetadataJSON: %v", err)
	}
	for _, key := range []string{"errors", "quota", "trace"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("merged ResponseMetadataJSON missing %q: %s", key, row.ResponseMetadataJSON.String)
		}
	}
}

func TestNormalizeUsageEventFieldsDerivedTotalParity(t *testing.T) {
	baseTS := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC).UnixMilli()

	t.Run("corrects legacy Claude double-counted reasoning when normalized_total_input_tokens is NULL", func(t *testing.T) {
		row := UsageEventNormalizationInput{
			TimestampMS:     baseTS,
			Provider:        sql.NullString{String: "anthropic", Valid: true},
			Model:           "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			// Legacy v1.14 derived total before cache normalization: 80 + 40 + 10 = 130.
			TotalTokens: 130,
			RawJSON:     sql.NullString{String: `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20}}`, Valid: true},
		}
		NormalizeUsageEventFields(&row)
		if row.CacheInputMode.String != usage.CacheInputModeSeparate || row.NormalizedTotalInputTokens.Int64 != 100 || row.TotalTokens != 140 {
			t.Fatalf("claude NULL normalized = (mode=%q I=%d T=%d), want (separate_from_input, 100, 140)",
				row.CacheInputMode.String, row.NormalizedTotalInputTokens.Int64, row.TotalTokens)
		}
	})

	t.Run("corrects Gemini auth_type alias stale separate derived total and missing total", func(t *testing.T) {
		staleRow := UsageEventNormalizationInput{
			TimestampMS:                baseTS,
			AuthType:                   sql.NullString{String: "aistudio", Valid: true},
			Model:                      "custom-alias",
			CacheInputMode:             sql.NullString{String: usage.CacheInputModeSeparate, Valid: true},
			InputTokens:                100,
			OutputTokens:               30,
			ReasoningTokens:            10,
			CachedTokens:               20,
			NormalizedTotalInputTokens: sql.NullInt64{Int64: 120, Valid: true},
			TotalTokens:                160,
			RawJSON:                    sql.NullString{String: `{"model":"custom-alias","auth_type":"aistudio","tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}}`, Valid: true},
		}
		NormalizeUsageEventFields(&staleRow)
		if staleRow.CacheInputMode.String != usage.CacheInputModeIncluded || staleRow.NormalizedTotalInputTokens.Int64 != 100 || staleRow.TotalTokens != 140 {
			t.Fatalf("gemini stale = (mode=%q I=%d T=%d), want (included_in_input, 100, 140)",
				staleRow.CacheInputMode.String, staleRow.NormalizedTotalInputTokens.Int64, staleRow.TotalTokens)
		}

		missingRow := UsageEventNormalizationInput{
			TimestampMS:     baseTS,
			AuthType:        sql.NullString{String: "gemini", Valid: true},
			Model:           "custom-alias",
			InputTokens:     100,
			OutputTokens:    30,
			ReasoningTokens: 10,
			CachedTokens:    20,
			TotalTokens:     0,
			RawJSON:         sql.NullString{String: `{"model":"custom-alias","auth_type":"gemini","tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}}`, Valid: true},
		}
		NormalizeUsageEventFields(&missingRow)
		if missingRow.TotalTokens != 140 {
			t.Fatalf("gemini missing total = %d, want 140", missingRow.TotalTokens)
		}

		// Without raw_json provenance, stored total_tokens=0 stays 0 (matches datamigration contract).
		noRawZeroRow := UsageEventNormalizationInput{
			TimestampMS:     baseTS,
			Provider:        sql.NullString{String: "anthropic", Valid: true},
			Model:           "claude-sonnet-4-5",
			InputTokens:     100,
			CacheReadTokens: 20,
			TotalTokens:     0,
		}
		NormalizeUsageEventFields(&noRawZeroRow)
		if noRawZeroRow.TotalTokens != 0 {
			t.Fatalf("no-raw stored zero total = %d, want 0", noRawZeroRow.TotalTokens)
		}
	})

	t.Run("preserves explicit total_tokens and TA-C04 canonical v2 breakdown", func(t *testing.T) {
		explicitRow := UsageEventNormalizationInput{
			TimestampMS:     baseTS,
			Provider:        sql.NullString{String: "anthropic", Valid: true},
			Model:           "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     155,
			RawJSON:         sql.NullString{String: `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":155}}`, Valid: true},
		}
		NormalizeUsageEventFields(&explicitRow)
		if explicitRow.TotalTokens != 155 {
			t.Fatalf("explicit total = %d, want 155", explicitRow.TotalTokens)
		}

		taC04Row := UsageEventNormalizationInput{
			TimestampMS:     baseTS,
			Model:           "claude-alias",
			InputTokens:     100,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     140,
			RawJSON: sql.NullString{
				String: `{"model":"claude-alias","tokens":{"input_tokens":100,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":140},"accounting_version":2,"token_breakdown":{"schema_version":2,"quality":"complete","unclassified_tokens":0,"total_tokens":140,"input":{"total_tokens":100,"uncached_tokens":80,"cache_read_tokens":20,"cache_write_tokens":0},"output":{"total_tokens":40,"non_reasoning_tokens":30,"reasoning_tokens":10}}}`,
				Valid:  true,
			},
		}
		NormalizeUsageEventFields(&taC04Row)
		if taC04Row.CacheInputMode.String != usage.CacheInputModeIncluded ||
			taC04Row.NormalizedUncachedInputTokens.Int64 != 80 ||
			taC04Row.NormalizedTotalInputTokens.Int64 != 100 ||
			taC04Row.TotalTokens != 140 {
			t.Fatalf("TA-C04 backfill = (mode=%q U=%d I=%d T=%d), want (included_in_input, 80, 100, 140)",
				taC04Row.CacheInputMode.String, taC04Row.NormalizedUncachedInputTokens.Int64, taC04Row.NormalizedTotalInputTokens.Int64, taC04Row.TotalTokens)
		}
	})

	t.Run("preserves colliding explicit total aliases and handles nonpositive stored totals consistently", func(t *testing.T) {
		// Collides with oldDerivedSeparate (100+40+10=150) when NormalizedTotalInputTokens is valid.
		aliasValidNorm := UsageEventNormalizationInput{
			TimestampMS:                baseTS,
			Provider:                   sql.NullString{String: "anthropic", Valid: true},
			Model:                      "claude-sonnet-4-5",
			InputTokens:                80,
			OutputTokens:               40,
			ReasoningTokens:            10,
			CacheReadTokens:            20,
			NormalizedTotalInputTokens: sql.NullInt64{Int64: 100, Valid: true},
			TotalTokens:                150,
			RawJSON:                    sql.NullString{String: `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":0,"totalTokens":150}}`, Valid: true},
		}
		NormalizeUsageEventFields(&aliasValidNorm)
		if aliasValidNorm.TotalTokens != 150 {
			t.Fatalf("colliding alias (valid norm) = %d, want 150", aliasValidNorm.TotalTokens)
		}

		// Collides with rawDerivedSeparate (80+40+10=130) when NormalizedTotalInputTokens is NULL.
		aliasNullNorm := UsageEventNormalizationInput{
			TimestampMS:     baseTS,
			Provider:        sql.NullString{String: "anthropic", Valid: true},
			Model:           "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     130,
			RawJSON:         sql.NullString{String: `{"model":"claude-sonnet-4-5","usage":{"total_tokens":null,"total":130}}`, Valid: true},
		}
		NormalizeUsageEventFields(&aliasNullNorm)
		if aliasNullNorm.TotalTokens != 130 {
			t.Fatalf("colliding alias (NULL norm) = %d, want 130", aliasNullNorm.TotalTokens)
		}

		// Nonpositive stored total recovers explicit alias from tokens, usage, and top-level.
		for _, tc := range []struct {
			name string
			raw  string
			want int64
		}{
			{"tokens", `{"tokens":{"total_tokens":0,"totalTokens":151}}`, 151},
			{"usage", `{"usage":{"total_tokens":null,"total":152}}`, 152},
			{"top-level", `{"total_tokens":0,"totalTokens":153}`, 153},
		} {
			r := UsageEventNormalizationInput{
				TimestampMS:     baseTS,
				Provider:        sql.NullString{String: "anthropic", Valid: true},
				Model:           "claude-sonnet-4-5",
				InputTokens:     80,
				OutputTokens:    40,
				CacheReadTokens: 20,
				TotalTokens:     0,
				RawJSON:         sql.NullString{String: tc.raw, Valid: true},
			}
			NormalizeUsageEventFields(&r)
			if r.TotalTokens != tc.want {
				t.Fatalf("nonpositive explicit %s = %d, want %d", tc.name, r.TotalTokens, tc.want)
			}
		}

		// Zero-token failed event stays 0; valid-zero prior normalized input differs from NULL.
		zeroFailed := UsageEventNormalizationInput{TimestampMS: baseTS, Model: "gpt-5", TotalTokens: 0}
		NormalizeUsageEventFields(&zeroFailed)
		if zeroFailed.TotalTokens != 0 {
			t.Fatalf("zero-token failed = %d, want 0", zeroFailed.TotalTokens)
		}

		validZeroNorm := UsageEventNormalizationInput{
			TimestampMS:                baseTS,
			Provider:                   sql.NullString{String: "anthropic", Valid: true},
			Model:                      "claude-sonnet-4-5",
			InputTokens:                80,
			OutputTokens:               40,
			ReasoningTokens:            10,
			CacheReadTokens:            20,
			NormalizedTotalInputTokens: sql.NullInt64{Int64: 0, Valid: true},
			TotalTokens:                130,
			RawJSON:                    sql.NullString{String: `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20}}`, Valid: true},
		}
		NormalizeUsageEventFields(&validZeroNorm)
		// When prior normalized total input was explicitly valid 0, old derived candidates are 40/50, so 130 is not rewritten.
		if validZeroNorm.TotalTokens != 130 {
			t.Fatalf("valid-zero prior norm = %d, want 130", validZeroNorm.TotalTokens)
		}
	})
}
