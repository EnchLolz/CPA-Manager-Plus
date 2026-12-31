package datamigration

import (
	"context"
	"database/sql"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestCorrectedDerivedTotalReasoningSemantics(t *testing.T) {
	validNoExplicitTotal := usage.RawCacheAccountingHints{ValidPayload: true, HasExplicitTotal: false}

	t.Run("included model corrects legacy double-counted reasoning", func(t *testing.T) {
		row := cacheAccountingRow{
			Provider:             "anthropic",
			DisplayModel:         "claude-sonnet-4-5",
			InputTokens:          80,
			OutputTokens:         40,
			ReasoningTokens:      10,
			CacheReadTokens:      20,
			NormalizedTotalInput: sql.NullInt64{Int64: 80, Valid: true},
			// Legacy bug: oldTotalInput(80) + output(40) + reasoning(10) = 130
			TotalTokens: 130,
		}
		ctx := usage.CacheInputContext{Provider: "anthropic", DisplayModel: "claude-sonnet-4-5"}
		accounting := usage.CacheAccounting{Mode: usage.CacheInputModeSeparate, TotalInputTokens: 100, UncachedInputTokens: 80, CacheReadTokens: 20}
		if got := correctedDerivedTotal(row, ctx, validNoExplicitTotal, accounting); got != 140 {
			t.Fatalf("got %d, want 140 (100 + 40 without double-counting reasoning 10)", got)
		}
	})

	t.Run("included model corrects semantic derived total when input total changes", func(t *testing.T) {
		row := cacheAccountingRow{
			Provider:             "anthropic",
			DisplayModel:         "claude-sonnet-4-5",
			InputTokens:          80,
			OutputTokens:         40,
			ReasoningTokens:      10,
			CacheReadTokens:      20,
			NormalizedTotalInput: sql.NullInt64{Int64: 80, Valid: true},
			// Semantic derived under old totalInput(80): 80 + 40 = 120
			TotalTokens: 120,
		}
		ctx := usage.CacheInputContext{Provider: "anthropic", DisplayModel: "claude-sonnet-4-5"}
		accounting := usage.CacheAccounting{Mode: usage.CacheInputModeSeparate, TotalInputTokens: 100, UncachedInputTokens: 80, CacheReadTokens: 20}
		if got := correctedDerivedTotal(row, ctx, validNoExplicitTotal, accounting); got != 140 {
			t.Fatalf("got %d, want 140", got)
		}
	})

	t.Run("gemini via auth_type keeps separate reasoning", func(t *testing.T) {
		row := cacheAccountingRow{
			AuthType:             "aistudio",
			DisplayModel:         "custom-alias",
			InputTokens:          100,
			OutputTokens:         30,
			ReasoningTokens:      10,
			CachedTokens:         20,
			NormalizedTotalInput: sql.NullInt64{Int64: 120, Valid: true},
			// Old derived under wrong separate input(120): 120 + 30 + 10 = 160
			TotalTokens: 160,
		}
		ctx := usage.CacheInputContext{AuthType: "aistudio", DisplayModel: "custom-alias"}
		accounting := usage.CacheAccounting{Mode: usage.CacheInputModeIncluded, TotalInputTokens: 100, UncachedInputTokens: 80, CacheReadTokens: 20}
		if got := correctedDerivedTotal(row, ctx, validNoExplicitTotal, accounting); got != 140 {
			t.Fatalf("got %d, want 140 (100 + 30 + 10)", got)
		}
	})

	t.Run("explicit total is preserved", func(t *testing.T) {
		row := cacheAccountingRow{
			Provider:             "anthropic",
			DisplayModel:         "claude-sonnet-4-5",
			InputTokens:          80,
			OutputTokens:         40,
			ReasoningTokens:      10,
			NormalizedTotalInput: sql.NullInt64{Int64: 80, Valid: true},
			TotalTokens:          130,
		}
		ctx := usage.CacheInputContext{Provider: "anthropic", DisplayModel: "claude-sonnet-4-5"}
		accounting := usage.CacheAccounting{Mode: usage.CacheInputModeSeparate, TotalInputTokens: 100}
		hints := usage.RawCacheAccountingHints{ValidPayload: true, HasExplicitTotal: true, ExplicitTotal: 130}
		if got := correctedDerivedTotal(row, ctx, hints, accounting); got != 130 {
			t.Fatalf("got %d, want 130 (explicit total preserved)", got)
		}
	})
	t.Run("included model with NULL normalized_total_input_tokens corrects legacy raw-input double-counted reasoning", func(t *testing.T) {
		row := cacheAccountingRow{
			Provider:        "anthropic",
			DisplayModel:    "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			// Pre-rev-2 row where normalized_total_input_tokens was NULL and total_tokens was raw 80 + 40 + 10 = 130.
			TotalTokens: 130,
		}
		ctx := usage.CacheInputContext{Provider: "anthropic", DisplayModel: "claude-sonnet-4-5"}
		accounting := usage.CacheAccounting{Mode: usage.CacheInputModeSeparate, TotalInputTokens: 100, UncachedInputTokens: 80, CacheReadTokens: 20}
		if got := correctedDerivedTotal(row, ctx, validNoExplicitTotal, accounting); got != 140 {
			t.Fatalf("got %d, want 140 (100 + 40 without double-counting reasoning 10)", got)
		}
	})
	t.Run("explicit total alias colliding with NULL rawDerivedSeparate is preserved", func(t *testing.T) {
		raw := `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":0,"totalTokens":130}}`
		hints := usage.RawCacheAccountingHintsFromJSON(raw)
		row := cacheAccountingRow{
			Provider:        "anthropic",
			DisplayModel:    "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     130,
		}
		ctx := usage.CacheInputContext{Provider: "anthropic", DisplayModel: "claude-sonnet-4-5"}
		accounting := usage.CacheAccounting{Mode: usage.CacheInputModeSeparate, TotalInputTokens: 100, UncachedInputTokens: 80, CacheReadTokens: 20}
		if got := correctedDerivedTotal(row, ctx, hints, accounting); got != 130 {
			t.Fatalf("got %d, want 130 (explicit totalTokens alias preserved)", got)
		}
	})
	t.Run("nonpositive stored total recovers explicit alias or derives while keeping zero-token failed events at zero", func(t *testing.T) {
		ctx := usage.CacheInputContext{Provider: "anthropic", DisplayModel: "claude-sonnet-4-5"}
		accounting := usage.CacheAccounting{Mode: usage.CacheInputModeSeparate, TotalInputTokens: 100, UncachedInputTokens: 80, CacheReadTokens: 20}
		hints := usage.RawCacheAccountingHintsFromJSON(`{"tokens":{"total_tokens":0,"totalTokens":155}}`)
		row := cacheAccountingRow{InputTokens: 80, OutputTokens: 40, ReasoningTokens: 10, CacheReadTokens: 20, TotalTokens: 0}
		if got := correctedDerivedTotal(row, ctx, hints, accounting); got != 155 {
			t.Fatalf("explicit alias recovery got %d, want 155", got)
		}
		// Without raw_json provenance, stored total_tokens=0 stays 0 (matches legacy datamigration tests).
		noRawZero := cacheAccountingRow{InputTokens: 100, CacheReadTokens: 20, TotalTokens: 0}
		if got := correctedDerivedTotal(noRawZero, ctx, usage.RawCacheAccountingHints{}, accounting); got != 0 {
			t.Fatalf("no-raw stored zero row got %d, want 0", got)
		}
		zeroFailed := cacheAccountingRow{TotalTokens: 0}
		if got := correctedDerivedTotal(zeroFailed, ctx, validNoExplicitTotal, usage.CacheAccounting{}); got != 0 {
			t.Fatalf("zero-token failed row got %d, want 0", got)
		}
	})
}

func TestUsageCacheAccountingMigrationReadsAuthTypeForDerivedTotal(t *testing.T) {
	db := openMigrationTestDB(t)
	// Row 1: Claude with legacy double-counted reasoning (stored included=80, output=40, reasoning=10, total=130) -> should migrate to separate=100, total=140.
	if _, err := db.Exec(`insert into usage_events (
		event_hash, timestamp_ms, timestamp, provider, auth_type, model, cache_input_mode,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_read_tokens,
		normalized_uncached_input_tokens, normalized_total_input_tokens,
		normalized_cache_read_tokens, normalized_cache_creation_tokens,
		total_tokens, raw_json, created_at_ms
	) values (
		'ta2-mig-claude', 1000, '2026-12-20T00:00:01Z', 'anthropic', '', 'claude-sonnet-4-5', 'included_in_input',
		80, 40, 10, 0, 20,
		60, 80, 20, 0,
		130, '{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20}}', 1000
	)`); err != nil {
		t.Fatalf("insert claude row: %v", err)
	}
	// Row 2: Custom alias identified as Gemini solely by auth_type='gemini' (stored separate=120, output=30, reasoning=10, total=160) -> migrate to included=100, total=140.
	if _, err := db.Exec(`insert into usage_events (
		event_hash, timestamp_ms, timestamp, provider, auth_type, model, cache_input_mode,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_read_tokens,
		normalized_uncached_input_tokens, normalized_total_input_tokens,
		normalized_cache_read_tokens, normalized_cache_creation_tokens,
		total_tokens, raw_json, created_at_ms
	) values (
		'ta2-mig-gemini-auth', 2000, '2026-12-20T00:00:02Z', '', 'gemini', 'custom-alias', 'separate_from_input',
		100, 30, 10, 20, 0,
		100, 120, 20, 0,
		160, '{"model":"custom-alias","auth_type":"gemini","cache_input_mode":"included_in_input","tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cached_tokens":20}}', 2000
	)`); err != nil {
		t.Fatalf("insert gemini auth_type row: %v", err)
	}
	// Row 3: Pre-TA-2 enriched Gemini alias row stored with separate_from_input(120),
	// no-reasoning derived total=150 (120+30), and auth_provider_snapshot='gemini' ->
	// must migrate to included_in_input(100) and total=140 (100+30+10).
	if _, err := db.Exec(`insert into usage_events (
		event_hash, timestamp_ms, timestamp, provider, auth_provider_snapshot, auth_type, model, cache_input_mode,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_read_tokens,
		normalized_uncached_input_tokens, normalized_total_input_tokens,
		normalized_cache_read_tokens, normalized_cache_creation_tokens,
		total_tokens, raw_json, created_at_ms
	) values (
		'ta2-mig-gemini-enriched-150', 3000, '2026-12-20T00:00:03Z', '', 'gemini', '', 'custom-alias', 'separate_from_input',
		100, 30, 10, 0, 20,
		100, 120, 20, 0,
		150, '{"model":"custom-alias","tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cache_read_tokens":20}}', 3000
	)`); err != nil {
		t.Fatalf("insert gemini enriched 150 row: %v", err)
	}

	markMigrationDiscovering(t, db)
	repo := New(db)
	if _, err := repo.DiscoverUsageCacheAccounting(context.Background()); err != nil {
		t.Fatalf("discover: %v", err)
	}
	for range 10 {
		res, err := repo.RunUsageCacheAccountingBatch(context.Background(), 10)
		if err != nil {
			t.Fatalf("run batch: %v", err)
		}
		if res.Completed {
			break
		}
	}

	assertAccounting(t, db, "ta2-mig-claude", "separate_from_input", 80, 100, 20, 0, 140)
	assertAccounting(t, db, "ta2-mig-gemini-auth", "included_in_input", 80, 100, 20, 0, 140)
	assertAccounting(t, db, "ta2-mig-gemini-enriched-150", "included_in_input", 80, 100, 20, 0, 140)
}

func TestLegacyTA04ImportInsertMigrationRoundTripPreservesCanonicalAccounting(t *testing.T) {
	db := openMigrationTestDB(t)
	ctx := context.Background()

	payload := `{
		"usage": {
			"apis": {
				"POST /v1/chat/completions": {
					"models": {
						"claude-alias": {
							"details": [
								{
									"timestamp": "2026-12-20T03:00:01Z",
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

	parsed, err := usage.ParseImportPayload([]byte(payload))
	if err != nil {
		t.Fatalf("ParseImportPayload: %v", err)
	}
	if len(parsed.Events) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(parsed.Events))
	}
	evRepo := usageevent.New(db)
	if _, err := evRepo.InsertBatch(ctx, parsed.Events); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	hash := parsed.Events[0].EventHash
	assertAccounting(t, db, hash, usage.CacheInputModeIncluded, 80, 100, 20, 0, 140)

	// Re-run cache-accounting migration on the persisted legacy TA-C04 row:
	// canonical v2 breakdown inside legacy {"detail": ...} raw_json must survive intact.
	markMigrationDiscovering(t, db)
	migRepo := New(db)
	if _, err := migRepo.DiscoverUsageCacheAccounting(ctx); err != nil {
		t.Fatalf("discover: %v", err)
	}
	for range 10 {
		res, err := migRepo.RunUsageCacheAccountingBatch(ctx, 10)
		if err != nil {
			t.Fatalf("run batch: %v", err)
		}
		if res.Completed {
			break
		}
	}

	assertAccounting(t, db, hash, usage.CacheInputModeIncluded, 80, 100, 20, 0, 140)
}
