package usageevent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

func TestPrepareUsageEventUsesRawJSONCanonicalAuthorityAndReasoningSemantics(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := New(db)
	ctx := context.Background()

	// TA-C04: weak model label ("claude-alias") must not override corroborated canonical v2 breakdown.
	tac04Raw := `{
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

	events := []usage.Event{
		{
			EventHash:       ta2TestHash("ta2-c04-weak-label"),
			TimestampMS:     1778000001000,
			Timestamp:       "2026-12-20T00:00:01Z",
			Model:           "claude-alias",
			InputTokens:     100,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     140,
			RawJSON:         tac04Raw,
			CreatedAtMS:     1778000001000,
		},
		{
			EventHash:       ta2TestHash("ta2-c04-strong-executor"),
			TimestampMS:     1778000002000,
			Timestamp:       "2026-12-20T00:00:02Z",
			ExecutorType:    "claude",
			Model:           "claude-alias",
			InputTokens:     100,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     140,
			RawJSON:         tac04Raw,
			CreatedAtMS:     1778000002000,
		},
		{
			EventHash:       ta2TestHash("ta2-derived-claude-included"),
			TimestampMS:     1778000003000,
			Timestamp:       "2026-12-20T00:00:03Z",
			Provider:        "anthropic",
			Model:           "claude-sonnet-4-5",
			InputTokens:     80,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     0,
			CreatedAtMS:     1778000003000,
		},
		{
			EventHash:       ta2TestHash("ta2-derived-gemini-separate"),
			TimestampMS:     1778000004000,
			Timestamp:       "2026-12-20T00:00:04Z",
			Provider:        "gemini",
			Model:           "gemini-2.5-pro",
			InputTokens:     100,
			OutputTokens:    30,
			ReasoningTokens: 10,
			CachedTokens:    20,
			TotalTokens:     0,
			CreatedAtMS:     1778000004000,
		},
		{
			EventHash:       ta2TestHash("ta2-derived-auth-type-aistudio"),
			TimestampMS:     1778000005000,
			Timestamp:       "2026-12-20T00:00:05Z",
			AuthType:        "aistudio",
			Model:           "custom-alias",
			InputTokens:     100,
			OutputTokens:    30,
			ReasoningTokens: 10,
			CachedTokens:    20,
			TotalTokens:     0,
			CreatedAtMS:     1778000005000,
		},
		{
			EventHash:       ta2TestHash("ta2-dirty-explicit-mode-falls-back-to-raw-json"),
			TimestampMS:     1778000006000,
			Timestamp:       "2026-12-20T00:00:06Z",
			Model:           "claude-alias",
			CacheInputMode:  "  unknown  ",
			InputTokens:     100,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     140,
			RawJSON: `{
				"tokens": {"cache_input_mode": "separate_from_input"},
				"accounting_version": 2,
				"token_breakdown": {
					"schema_version": 2,
					"quality": "complete",
					"unclassified_tokens": 0,
					"total_tokens": 140,
					"input": {"total_tokens": 100, "uncached_tokens": 80, "cache_read_tokens": 20, "cache_write_tokens": 0},
					"output": {"total_tokens": 40, "non_reasoning_tokens": 30, "reasoning_tokens": 10}
				}
			}`,
			CreatedAtMS: 1778000006000,
		},
		{
			EventHash:       ta2TestHash("ta2-stale-derived-mode-does-not-override-raw-canonical"),
			TimestampMS:     1778000007000,
			Timestamp:       "2026-12-20T00:00:07Z",
			Model:           "claude-alias",
			CacheInputMode:  usage.CacheInputModeSeparate,
			InputTokens:     100,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     140,
			RawJSON:         tac04Raw,
			CreatedAtMS:     1778000007000,
		},
		{
			EventHash:       ta2TestHash("ta2-stale-derived-mode-does-not-override-raw-explicit"),
			TimestampMS:     1778000008000,
			Timestamp:       "2026-12-20T00:00:08Z",
			Model:           "claude-alias",
			CacheInputMode:  usage.CacheInputModeSeparate,
			InputTokens:     100,
			OutputTokens:    40,
			ReasoningTokens: 10,
			CacheReadTokens: 20,
			TotalTokens:     140,
			RawJSON:         `{"tokens":{"cache_input_mode":"included_in_input"}}`,
			CreatedAtMS:     1778000008000,
		},
	}

	res, err := repo.InsertBatch(ctx, events)
	if err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	if res.Inserted != len(events) {
		t.Fatalf("inserted = %d, want %d", res.Inserted, len(events))
	}

	assertRow := func(hash string, wantMode string, wantUncached, wantTotalInput, wantTotal int64) {
		t.Helper()
		var mode string
		var uncached, totalInput, total int64
		if err := db.QueryRowContext(ctx, `select cache_input_mode, normalized_uncached_input_tokens, normalized_total_input_tokens, total_tokens from usage_events where event_hash = ?`, hash).
			Scan(&mode, &uncached, &totalInput, &total); err != nil {
			t.Fatalf("query %s: %v", hash, err)
		}
		if mode != wantMode || uncached != wantUncached || totalInput != wantTotalInput || total != wantTotal {
			t.Fatalf("%s got (mode=%q, uncached=%d, totalInput=%d, total=%d), want (%q, %d, %d, %d)",
				hash, mode, uncached, totalInput, total, wantMode, wantUncached, wantTotalInput, wantTotal)
		}
	}

	assertRow(events[0].EventHash, usage.CacheInputModeIncluded, 80, 100, 140)
	assertRow(events[1].EventHash, usage.CacheInputModeSeparate, 100, 120, 140)
	assertRow(events[2].EventHash, usage.CacheInputModeSeparate, 80, 100, 140)
	assertRow(events[3].EventHash, usage.CacheInputModeIncluded, 80, 100, 140)
	assertRow(events[4].EventHash, usage.CacheInputModeIncluded, 80, 100, 140)
	assertRow(events[5].EventHash, usage.CacheInputModeSeparate, 100, 120, 140)
	assertRow(events[6].EventHash, usage.CacheInputModeIncluded, 80, 100, 140)
	assertRow(events[7].EventHash, usage.CacheInputModeIncluded, 80, 100, 140)
}

func TestPrepareUsageEventRecomputesDerivedTotalAfterSnapshotEnrichmentAndPreservesExplicitTotal(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := New(db)
	ctx := context.Background()

	// 1. NormalizeRaw -> account snapshot enrichment -> InsertBatch -> read-back (H3):
	// Initial payload has unknown alias, no provider/executor, fine-grained cache_read=20,
	// and NO reported total. NormalizeRaw initially classifies separate_from_input (I=120, T=150).
	// After collector enriches AuthProviderSnapshot="gemini", persistence reclassifies to
	// included_in_input (I=100) AND must recompute derived total to 100+30+10 = 140.
	rawDerived := []byte(`{
		"timestamp":"2026-12-20T04:00:01Z",
		"model":"custom-alias",
		"auth_index":"auth-gemini-1",
		"tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cache_read_tokens":20}
	}`)
	enriched, err := usage.NormalizeRaw(rawDerived)
	if err != nil {
		t.Fatalf("NormalizeRaw derived: %v", err)
	}
	if enriched.CacheInputMode != usage.CacheInputModeSeparate || enriched.TotalTokens != 150 {
		t.Fatalf("pre-enrichment = (mode=%q, total=%d), want (separate_from_input, 150)", enriched.CacheInputMode, enriched.TotalTokens)
	}
	enriched.AuthProviderSnapshot = "gemini"

	// 2. Same shape WITH an explicit total (150, matching pre-enrichment derived total) must preserve 150.
	rawExplicitSame := []byte(`{
		"timestamp":"2026-12-20T04:00:02Z",
		"model":"custom-alias",
		"auth_index":"auth-gemini-1",
		"tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":150}
	}`)
	enrichedExplicitSame, err := usage.NormalizeRaw(rawExplicitSame)
	if err != nil {
		t.Fatalf("NormalizeRaw explicit(150): %v", err)
	}
	enrichedExplicitSame.AuthProviderSnapshot = "gemini"

	// 3. Same shape WITH a deliberately different explicit total (177) must preserve 177.
	rawExplicit := []byte(`{
		"timestamp":"2026-12-20T04:00:02Z",
		"model":"custom-alias",
		"auth_index":"auth-gemini-2",
		"tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":177}
	}`)
	enrichedExplicit, err := usage.NormalizeRaw(rawExplicit)
	if err != nil {
		t.Fatalf("NormalizeRaw explicit: %v", err)
	}
	enrichedExplicit.AuthProviderSnapshot = "gemini"
	// 3. Raw JSONL with explicit mode only inside nested raw_json and no reported total:
	rawNestedMode := []byte(`{
		"timestamp":"2026-12-20T04:00:03Z",
		"model":"custom-alias",
		"tokens":{"input_tokens":100,"output_tokens":30,"reasoning_tokens":10,"cache_read_tokens":20},
		"raw_json":"{\"tokens\":{\"cache_input_mode\":\"included_in_input\"}}"
	}`)
	nestedEvent, err := usage.NormalizeRaw(rawNestedMode)
	if err != nil {
		t.Fatalf("NormalizeRaw nested explicit mode: %v", err)
	}
	if nestedEvent.CacheInputMode != usage.CacheInputModeIncluded || nestedEvent.TotalTokens != 130 {
		t.Fatalf("nested explicit mode NormalizeRaw = (mode=%q, total=%d), want (included_in_input, 130)", nestedEvent.CacheInputMode, nestedEvent.TotalTokens)
	}

	if _, err := repo.InsertBatch(ctx, []usage.Event{enriched, enrichedExplicitSame, enrichedExplicit, nestedEvent}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}

	recent, err := repo.ListRecent(ctx, 10)
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	byHash := map[string]usage.Event{}
	for _, ev := range recent {
		byHash[ev.EventHash] = ev
	}

	gotDerived := byHash[enriched.EventHash]
	if gotDerived.CacheInputMode != usage.CacheInputModeIncluded ||
		gotDerived.NormalizedUncachedInputTokens != 80 ||
		gotDerived.NormalizedTotalInputTokens != 100 ||
		gotDerived.TotalTokens != 140 {
		t.Fatalf("enriched derived read-back = (mode=%q, U=%d, I=%d, T=%d), want (included_in_input, 80, 100, 140)",
			gotDerived.CacheInputMode, gotDerived.NormalizedUncachedInputTokens, gotDerived.NormalizedTotalInputTokens, gotDerived.TotalTokens)
	}

	gotExplicitSame := byHash[enrichedExplicitSame.EventHash]
	if gotExplicitSame.CacheInputMode != usage.CacheInputModeIncluded ||
		gotExplicitSame.NormalizedTotalInputTokens != 100 ||
		gotExplicitSame.TotalTokens != 150 {
		t.Fatalf("enriched explicit(150) read-back = (mode=%q, I=%d, T=%d), want (included_in_input, 100, 150)",
			gotExplicitSame.CacheInputMode, gotExplicitSame.NormalizedTotalInputTokens, gotExplicitSame.TotalTokens)
	}

	gotExplicit := byHash[enrichedExplicit.EventHash]
	if gotExplicit.CacheInputMode != usage.CacheInputModeIncluded ||
		gotExplicit.NormalizedTotalInputTokens != 100 ||
		gotExplicit.TotalTokens != 177 {
		t.Fatalf("enriched explicit read-back = (mode=%q, I=%d, T=%d), want (included_in_input, 100, 177)",
			gotExplicit.CacheInputMode, gotExplicit.NormalizedTotalInputTokens, gotExplicit.TotalTokens)
	}

	gotNested := byHash[nestedEvent.EventHash]
	if gotNested.CacheInputMode != usage.CacheInputModeIncluded ||
		gotNested.NormalizedTotalInputTokens != 100 ||
		gotNested.TotalTokens != 130 {
		t.Fatalf("nested explicit mode read-back = (mode=%q, I=%d, T=%d), want (included_in_input, 100, 130)",
			gotNested.CacheInputMode, gotNested.NormalizedTotalInputTokens, gotNested.TotalTokens)
	}
}

func TestPrepareUsageEventRecoversExplicitTotalAliasWhenStoredTotalNonpositive(t *testing.T) {
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := New(db)
	ev := usage.Event{
		EventHash:       ta2TestHash("prepare-explicit-alias-zero-stored"),
		TimestampMS:     1_766_232_000_000,
		Timestamp:       "2026-12-20T12:00:00Z",
		Provider:        "anthropic",
		Model:           "claude-sonnet-4-5",
		InputTokens:     80,
		OutputTokens:    40,
		ReasoningTokens: 10,
		CacheReadTokens: 20,
		TotalTokens:     0,
		RawJSON:         `{"model":"claude-sonnet-4-5","tokens":{"input_tokens":80,"output_tokens":40,"reasoning_tokens":10,"cache_read_tokens":20,"total_tokens":0,"totalTokens":155}}`,
	}
	if _, err := repo.InsertBatch(context.Background(), []usage.Event{ev}); err != nil {
		t.Fatalf("InsertBatch: %v", err)
	}
	recent, err := repo.ListRecent(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if len(recent) != 1 || recent[0].TotalTokens != 155 {
		t.Fatalf("stored event = %+v, want TotalTokens=155 from explicit totalTokens alias", recent)
	}
}

func ta2TestHash(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}
